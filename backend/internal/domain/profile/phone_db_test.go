/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The caller's own phone number, proven by an SMS code: kept once the code
 * comes back, taken from whoever held it before, and unverified again when
 * the number changes by any other path.
 */

package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The code is recorded and committed before the SMS is sent, so the gateway is
// called on no open transaction. A send the gateway refuses must then leave
// what a rolled-back transaction used to: no code to wait for — nothing
// pending, no resend wait, nothing spent of the hour's budget.
func TestAPhoneCodeThatWasNotSentLeavesNothingToWaitFor(t *testing.T) {
	f := newProfileFixture(t)
	var refusing atomic.Bool
	refusing.Store(true)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if refusing.Load() {
			http.Error(w, "no such subscriber", http.StatusBadRequest)
		}
	}))
	t.Cleanup(gateway.Close)
	t.Setenv("GEREGE_API_URL", gateway.URL)
	t.Setenv("GEREGE_API_KEY", "test-key")
	token := f.freshSession(t)
	start := func() *httptest.ResponseRecorder {
		return f.doWithSession(t, token, http.MethodPost, "/api/v1/me/phone/start", `{"phone":"99112255"}`)
	}

	wantCode(t, start(), http.StatusBadGateway, "sms_rejected", "a send the gateway refused")

	var kept int
	if err := f.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM registry.phone_codes WHERE user_id = $1`, f.userID).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != 0 {
		t.Fatalf("a code that never left is still recorded (%d rows)", kept)
	}

	// Asking again straight away is not "wait before asking for another code".
	refusing.Store(false)
	if res := start(); res.Code != http.StatusOK {
		t.Fatalf("the next try answered %d: %s", res.Code, res.Body.String())
	}
}

// smsGateway stands in for the SMS gateway and keeps what it was asked to send.
func smsGateway(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var last string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var msg struct {
			Message string `json:"message_value"`
		}
		_ = json.Unmarshal(body, &msg)
		mu.Lock()
		last = msg.Message
		mu.Unlock()
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GEREGE_API_URL", srv.URL)
	t.Setenv("GEREGE_API_KEY", "test-key")
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		code := sixDigits.FindString(last)
		if code == "" {
			t.Fatalf("no code was sent (last message %q)", last)
		}
		return code
	}
}

func (f *profileFixture) phoneState(t *testing.T, userID string) (phone string, verified bool) {
	t.Helper()
	if err := f.pool.QueryRow(context.Background(),
		`SELECT phone, phone_verified_at IS NOT NULL FROM registry.users WHERE id = $1`, userID).Scan(&phone, &verified); err != nil {
		t.Fatal(err)
	}
	return phone, verified
}

func TestAPhoneIsKeptOnceItsCodeComesBackAndTakenFromItsLastHolder(t *testing.T) {
	f := newProfileFixture(t)
	lastCode := smsGateway(t)
	ctx := context.Background()
	token := f.freshSession(t)

	// Somebody else verified this number before the carrier reissued it.
	var previous string
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO registry.users (email, password_hash, name, phone, phone_verified_at)
		VALUES ('prev-' || substr(gen_random_uuid()::text, 1, 8) || '@example.com', 'x', 'Previous', '99112233', now())
		RETURNING id::text`).Scan(&previous); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, previous) })

	wantCode(t, f.doWithSession(t, token, http.MethodPost, "/api/v1/me/phone/start", `{"phone":"12345"}`),
		http.StatusBadRequest, "phone_invalid", "a malformed number")

	res := f.doWithSession(t, token, http.MethodPost, "/api/v1/me/phone/start", `{"phone":"+976 9911-2233"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("start answered %d: %s", res.Code, res.Body.String())
	}
	var pending pendingPhone
	if err := json.Unmarshal(res.Body.Bytes(), &pending); err != nil || pending.Phone != "99112233" {
		t.Fatalf("start answered %s (%v)", res.Body.String(), err)
	}
	code := lastCode()

	wantCode(t, f.doWithSession(t, token, http.MethodPost, "/api/v1/me/phone/start", `{"phone":"99112233"}`),
		http.StatusTooManyRequests, "rate_limited", "a second code within the minute")

	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	confirm := func(c string) *httptest.ResponseRecorder {
		return f.doWithSession(t, token, http.MethodPost, "/api/v1/me/phone/confirm", fmt.Sprintf(`{"id":%q,"code":%q}`, pending.ID, c))
	}
	wantCode(t, confirm(wrong), http.StatusBadRequest, "code_wrong", "a wrong code")
	if res := confirm(code); res.Code != http.StatusOK {
		t.Fatalf("confirm answered %d: %s", res.Code, res.Body.String())
	}
	wantCode(t, confirm(code), http.StatusGone, "code_spent", "the same code twice")

	if phone, verified := f.phoneState(t, f.userID); phone != "99112233" || !verified {
		t.Fatalf("the caller has %q verified=%v", phone, verified)
	}
	if _, verified := f.phoneState(t, previous); verified {
		t.Fatal("the previous holder still has the number verified")
	}

	// Changed by any other path, the number is no longer the proven one.
	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET phone = '88112233' WHERE id = $1`, f.userID); err != nil {
		t.Fatal(err)
	}
	if _, verified := f.phoneState(t, f.userID); verified {
		t.Fatal("a changed number stayed verified")
	}
}

func TestAPhoneCodeIsRefusedWithoutAGateway(t *testing.T) {
	f := newProfileFixture(t)
	t.Setenv("GEREGE_API_KEY", "")
	wantCode(t, f.doWithSession(t, f.freshSession(t), http.MethodPost, "/api/v1/me/phone/start", `{"phone":"99112233"}`),
		http.StatusServiceUnavailable, "sms_unavailable", "a deployment with no SMS key")
}

// CONTACT_MOCK_MODE, outside production: no gateway, the code in the answer, and it proves the number.
// In production the flag does nothing.
func TestAPhoneCodeUnderContactMockModeComesBackInTheAnswer(t *testing.T) {
	f := newProfileFixture(t)
	t.Setenv("GEREGE_API_KEY", "")
	t.Setenv("CONTACT_MOCK_MODE", "true")
	t.Setenv("ENVIRONMENT", "development")
	token := f.freshSession(t)
	res := f.doWithSession(t, token, http.MethodPost, "/api/v1/me/phone/start", `{"phone":"99112244"}`)
	var pending pendingPhone
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &pending) != nil || len(pending.MockCode) != 6 {
		t.Fatalf("start answered %d: %s", res.Code, res.Body.String())
	}
	if res := f.doWithSession(t, token, http.MethodPost, "/api/v1/me/phone/confirm",
		fmt.Sprintf(`{"id":%q,"code":%q}`, pending.ID, pending.MockCode)); res.Code != http.StatusOK {
		t.Fatalf("confirm answered %d: %s", res.Code, res.Body.String())
	}
	if phone, verified := f.phoneState(t, f.userID); phone != "99112244" || !verified {
		t.Fatalf("the caller has %q verified=%v", phone, verified)
	}

	t.Setenv("ENVIRONMENT", "production")
	wantCode(t, f.doWithSession(t, f.freshSession(t), http.MethodPost, "/api/v1/me/phone/start", `{"phone":"99112255"}`),
		http.StatusServiceUnavailable, "sms_unavailable", "the mock flag in production")
}

// A code's expiry is its lifetime added to the database's clock, the one
// confirming compares it with. created_at defaults to NOW() in the same
// transaction, so an expiry from the same clock is that instant plus the
// lifetime to the microsecond; one computed in this process never is.
func TestAPhoneCodeExpiresOnTheDatabasesClock(t *testing.T) {
	f := newProfileFixture(t)
	smsGateway(t)
	res := f.doWithSession(t, f.freshSession(t), http.MethodPost, "/api/v1/me/phone/start", `{"phone":"99112244"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("start answered %d: %s", res.Code, res.Body.String())
	}
	var pending pendingPhone
	if err := json.Unmarshal(res.Body.Bytes(), &pending); err != nil {
		t.Fatalf("start answered %s (%v)", res.Body.String(), err)
	}
	var exact bool
	var stored time.Time
	if err := f.pool.QueryRow(context.Background(),
		`SELECT expires_at = created_at + $2::interval, expires_at FROM registry.phone_codes WHERE id = $1`,
		pending.ID, phoneCodeTTL.String()).Scan(&exact, &stored); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus the lifetime: it came from another clock")
	}
	if !pending.ExpiresAt.Equal(stored) {
		t.Errorf("the answer says the code expires at %v, the row holds %v", pending.ExpiresAt, stored)
	}
}

func TestTheAccountsOwnAddressCanBeProven(t *testing.T) {
	f := newProfileFixture(t)
	token := f.freshSession(t)
	address := f.email(t)

	id := f.startChange(t, token, address)
	if res := f.confirm(t, token, id, f.lastCode(t, address)); res.Code != http.StatusOK || !json.Valid(res.Body.Bytes()) ||
		!strings.Contains(res.Body.String(), `"verified"`) {
		t.Fatalf("confirming the own address answered %d: %s", res.Code, res.Body.String())
	}
	wantCode(t, f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", fmt.Sprintf(`{"email":%q}`, address)),
		http.StatusBadRequest, "email_unchanged", "proving a proven address again")
}
