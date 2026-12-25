/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The caller's own address, changed from the profile: a code goes to the new
 * one, and the address is kept when it comes back — on a fresh session, in
 * five tries, once. Whatever happens on the way, the account keeps the
 * address it had.
 *
 *	AUTH_TEST_DATABASE_URL=postgres://... go test ./internal/domain/profile/
 */

package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
)

var sixDigits = regexp.MustCompile(`\b[0-9]{6}\b`)

// freshSession is a session an e-ID sign-in opened just now.
func (f *profileFixture) freshSession(t *testing.T) string {
	t.Helper()
	token, _, err := f.sessions.Create(context.Background(), f.userID, f.workspaceID, "eid", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatalf("create a session: %v", err)
	}
	return token
}

// startChange asks for a code to email and answers the change's id.
func (f *profileFixture) startChange(t *testing.T, token, email string) string {
	t.Helper()
	res := f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", fmt.Sprintf(`{"email":%q}`, email))
	if res.Code != http.StatusOK {
		t.Fatalf("starting a change to %s answered %d: %s", email, res.Code, res.Body.String())
	}
	var pending pendingEmailChange
	if err := json.Unmarshal(res.Body.Bytes(), &pending); err != nil || pending.ID == "" {
		t.Fatalf("the start answered no id (%v): %s", err, res.Body.String())
	}
	return pending.ID
}

// lastCode is the code in the newest message to `to`.
func (f *profileFixture) lastCode(t *testing.T, to string) string {
	t.Helper()
	for i := len(f.mail) - 1; i >= 0; i-- {
		if f.mail[i].to == to {
			if code := sixDigits.FindString(f.mail[i].body); code != "" {
				return code
			}
		}
	}
	t.Fatalf("no code was mailed to %s (mail: %+v)", to, f.mail)
	return ""
}

func (f *profileFixture) confirm(t *testing.T, token, id, code string) *httptest.ResponseRecorder {
	t.Helper()
	return f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/confirm", fmt.Sprintf(`{"id":%q,"code":%q}`, id, code))
}

func (f *profileFixture) email(t *testing.T) string {
	t.Helper()
	var email string
	if err := f.pool.QueryRow(context.Background(), `SELECT email FROM registry.users WHERE id = $1`, f.userID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	return email
}

func (f *profileFixture) changeStatus(t *testing.T, id string) string {
	t.Helper()
	var status string
	if err := f.pool.QueryRow(context.Background(),
		`SELECT status FROM workspace.email_verifications WHERE id = $1`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

func wantCode(t *testing.T, res *httptest.ResponseRecorder, status int, code, what string) {
	t.Helper()
	if res.Code != status || !strings.Contains(res.Body.String(), `"`+code+`"`) {
		t.Fatalf("%s answered %d, want %d %s: %s", what, res.Code, status, code, res.Body.String())
	}
}

func TestAnAddressChangesOnceItsCodeComesBack(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	old := f.email(t)
	kept := f.freshSession(t)
	other := f.freshSession(t)
	newAddress := "new-" + f.userID[:8] + "@example.org"

	id := f.startChange(t, kept, "  New-"+f.userID[:8]+"@Example.ORG ")
	code := f.lastCode(t, newAddress)

	res := f.doWithSession(t, kept, http.MethodGet, "/api/v1/me/email", "")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"`+id+`"`) {
		t.Fatalf("the profile does not show the pending change: %d %s", res.Code, res.Body.String())
	}

	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	res = f.confirm(t, kept, id, wrong)
	wantCode(t, res, http.StatusBadRequest, "code_wrong", "a wrong code")
	if !strings.Contains(res.Body.String(), `"attempts_left":4`) {
		t.Errorf("a first wrong code does not leave four tries: %s", res.Body.String())
	}
	if got := f.email(t); got != old {
		t.Fatalf("a wrong code changed the address to %s", got)
	}

	if res := f.confirm(t, kept, id, code); res.Code != http.StatusOK {
		t.Fatalf("the right code answered %d: %s", res.Code, res.Body.String())
	}
	if got := f.email(t); got != newAddress {
		t.Fatalf("the address is %s, want %s", got, newAddress)
	}
	if status := f.changeStatus(t, id); status != "VERIFIED" {
		t.Errorf("the change is %s, want VERIFIED", status)
	}
	if res := f.confirm(t, kept, id, code); res.Code != http.StatusGone {
		t.Errorf("the same code a second time answered %d, want 410", res.Code)
	}

	if _, err := f.sessions.Resolve(ctx, kept); err != nil {
		t.Errorf("the session that made the change no longer resolves: %v", err)
	}
	if _, err := f.sessions.Resolve(ctx, other); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Errorf("another session survived the change (err = %v)", err)
	}

	told := false
	for _, m := range f.mail {
		if m.to == old && strings.Contains(m.body, newAddress) {
			told = true
		}
	}
	if !told {
		t.Errorf("the old address was not told of the change (mail: %+v)", f.mail)
	}

	res = f.doWithSession(t, kept, http.MethodGet, "/api/v1/me/email", "")
	var shown struct {
		Email    string `json:"email"`
		Verified bool   `json:"verified"`
		Pending  any    `json:"pending"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &shown); err != nil || shown.Email != newAddress || !shown.Verified || shown.Pending != nil {
		t.Errorf("the profile shows %+v (err %v), want the new address, verified, nothing pending", shown, err)
	}

	// A proven address is one notifications are mailed to (00149).
	if _, err := f.pool.Exec(ctx,
		`SELECT registry.notify($1, 'test', 'email-change', 'test.kind', '{"mn":"t"}', '{"mn":"b"}', '', true)`, f.userID); err != nil {
		t.Fatalf("notify: %v", err)
	}
	var mailed string
	if err := f.pool.QueryRow(ctx,
		`SELECT email_state FROM registry.notifications WHERE user_id = $1 AND key = 'email-change'`, f.userID).Scan(&mailed); err != nil {
		t.Fatal(err)
	}
	if mailed != "pending" {
		t.Errorf("a notification to the proven address is %q, want it queued for mail", mailed)
	}
}

func TestAnAddressChangeNeedsAFreshSignIn(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	body := `{"email":"fresh-` + f.userID[:8] + `@example.org"}`

	wantCode(t, f.do(t, http.MethodPost, "/api/v1/me/email/start", body),
		http.StatusForbidden, FreshSignInRequiredCode, "a change with no session token")

	stale := f.freshSession(t)
	if _, err := f.pool.Exec(ctx,
		`UPDATE workspace.sessions SET created_at = NOW() - make_interval(secs => $2::float8) WHERE token_hash = $1`,
		auth.HashSessionToken(stale), (EmailSignInWindow + time.Minute).Seconds()); err != nil {
		t.Fatalf("age the session: %v", err)
	}
	wantCode(t, f.doWithSession(t, stale, http.MethodPost, "/api/v1/me/email/start", body),
		http.StatusForbidden, FreshSignInRequiredCode, "a change from a session older than the window")

	pin, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "staff-pin", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.doWithSession(t, pin, http.MethodPost, "/api/v1/me/email/start", body),
		http.StatusForbidden, FreshSignInRequiredCode, "a change from a staff-PIN session")

	if len(f.mail) != 0 {
		t.Fatalf("a refused change still mailed a code: %+v", f.mail)
	}
}

func TestFiveWrongCodesSpendTheChange(t *testing.T) {
	f := newProfileFixture(t)
	old := f.email(t)
	token := f.freshSession(t)
	address := "guess-" + f.userID[:8] + "@example.org"
	id := f.startChange(t, token, address)
	code := f.lastCode(t, address)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 0; i < maxCodeAttempts; i++ {
		wantCode(t, f.confirm(t, token, id, wrong), http.StatusBadRequest, "code_wrong", fmt.Sprintf("wrong code %d", i+1))
	}
	wantCode(t, f.confirm(t, token, id, code), http.StatusGone, "code_spent", "the right code after five wrong ones")
	if got := f.email(t); got != old {
		t.Fatalf("a spent change still changed the address to %s", got)
	}
}

func TestACodeIsTheSessionOwnersAndExpires(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	token := f.freshSession(t)
	address := "late-" + f.userID[:8] + "@example.org"
	id := f.startChange(t, token, address)
	code := f.lastCode(t, address)

	// Somebody else's session cannot spend this person's code.
	var stranger string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Stranger') RETURNING id::text`,
		"stranger-"+f.userID[:8]+"@example.com").Scan(&stranger); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, stranger) })
	srv := New(f.pool, f.sessions, nil)
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(`{"id":%q,"code":%q}`, id, code)))
	req = req.WithContext(auth.WithUserContext(req.Context(), auth.UserClaims{UserID: stranger, WorkspaceID: f.workspaceID}))
	rec := httptest.NewRecorder()
	srv.HandleConfirmEmailChange(rec, req)
	wantCode(t, rec, http.StatusGone, "code_spent", "another person's confirm")

	if _, err := f.pool.Exec(ctx,
		`UPDATE workspace.email_verifications SET expires_at = NOW() - INTERVAL '1 second' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.confirm(t, token, id, code), http.StatusGone, "code_spent", "an expired code")
	if got := f.email(t); got == address {
		t.Fatal("an expired code changed the address")
	}
}

func TestAskingAgainWaitsAndRetiresTheFirstCode(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	token := f.freshSession(t)
	first := f.startChange(t, token, "first-"+f.userID[:8]+"@example.org")

	res := f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", `{"email":"second-`+f.userID[:8]+`@example.org"}`)
	wantCode(t, res, http.StatusTooManyRequests, "rate_limited", "a second code at once")
	if res.Header().Get("Retry-After") == "" {
		t.Error("a refused resend says nothing of when to try again")
	}

	if _, err := f.pool.Exec(ctx,
		`UPDATE workspace.email_verifications SET created_at = NOW() - INTERVAL '2 minutes' WHERE id = $1`, first); err != nil {
		t.Fatal(err)
	}
	second := f.startChange(t, token, "second-"+f.userID[:8]+"@example.org")
	if status := f.changeStatus(t, first); status != "EXPIRED" {
		t.Errorf("the first code is %s after a second was asked for, want EXPIRED", status)
	}
	wantCode(t, f.confirm(t, token, first, f.lastCode(t, "first-"+f.userID[:8]+"@example.org")),
		http.StatusGone, "code_spent", "the retired first code")
	if res := f.confirm(t, token, second, f.lastCode(t, "second-"+f.userID[:8]+"@example.org")); res.Code != http.StatusOK {
		t.Fatalf("the second code answered %d: %s", res.Code, res.Body.String())
	}
}

func TestAnAddressAnotherAccountHoldsIsRefusedWhenKept(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	old := f.email(t)
	taken := "taken-" + f.userID[:8] + "@example.org"
	var holder string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Holder') RETURNING id::text`,
		strings.ToUpper(taken)).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, holder) })

	token := f.freshSession(t)
	// Not refused when asked: whether an address is registered is not this
	// screen's to tell.
	id := f.startChange(t, token, taken)
	wantCode(t, f.confirm(t, token, id, f.lastCode(t, taken)), http.StatusConflict, "email_taken", "keeping a taken address")
	if got := f.email(t); got != old {
		t.Fatalf("the address became %s", got)
	}
	if status := f.changeStatus(t, id); status != "EXPIRED" {
		t.Errorf("a settled refusal left the change %s, want EXPIRED", status)
	}
}

func TestTheInventedShapesAndAnUnlinkedEIDAccountAreRefused(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	token := f.freshSession(t)
	for _, email := range []string{"x@identity.invalid", "7654321@gemail.com", "not an address", "a@b.c, d@e.f"} {
		wantCode(t, f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", fmt.Sprintf(`{"email":%q}`, email)),
			http.StatusBadRequest, "email_invalid", "choosing "+email)
	}

	// e-ID finds an account without a Gerege number only by this address.
	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET email = $2, ge_id = NULL WHERE id = $1`,
		f.userID, "eid+"+strings.ReplaceAll(f.userID, "-", "")+"@identity.invalid"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", `{"email":"me-`+f.userID[:8]+`@example.org"}`),
		http.StatusForbidden, "eid_address_link", "changing an unlinked e-ID account's address")
	res := f.doWithSession(t, token, http.MethodGet, "/api/v1/me/email", "")
	if !strings.Contains(res.Body.String(), `"can_change":false`) || !strings.Contains(res.Body.String(), `"invented":true`) ||
		!strings.Contains(res.Body.String(), `"blocked":"eid_address_link"`) {
		t.Errorf("the profile offers the change on an unlinked e-ID account: %s", res.Body.String())
	}
	if len(f.mail) != 0 {
		t.Fatalf("a refused change mailed something: %+v", f.mail)
	}
}

// An account an SSO provider opened without a verified address is found by the
// provider's subject, not by the address made up for it: its owner can prove one.
func TestAnAccountAnSSOProviderOpenedGetsItsFirstAddress(t *testing.T) {
	f := newProfileFixture(t)
	token := f.freshSession(t)
	if _, err := f.pool.Exec(context.Background(), `UPDATE registry.users SET email = $2, ge_id = NULL WHERE id = $1`,
		f.userID, "sso+"+strings.ReplaceAll(f.userID, "-", "")+"@identity.invalid"); err != nil {
		t.Fatal(err)
	}
	address := "sso-" + f.userID[:8] + "@example.org"
	id := f.startChange(t, token, address)
	if res := f.confirm(t, token, id, f.lastCode(t, address)); res.Code != http.StatusOK {
		t.Fatalf("the code answered %d: %s", res.Code, res.Body.String())
	}
	if got := f.email(t); got != address {
		t.Fatalf("the address is %s, want the one just proved", got)
	}
}

// An e-ID account with its Gerege number shows no address, takes a real one,
// and its invented address is not written to.
func TestAnEIDAccountGetsItsFirstAddress(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	geID := time.Now().UnixNano() % 1_000_000_000
	invented := fmt.Sprintf("%d@gemail.com", geID)
	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET email = $2, ge_id = $3 WHERE id = $1`, f.userID, invented, geID); err != nil {
		t.Fatal(err)
	}
	token := f.freshSession(t)
	res := f.doWithSession(t, token, http.MethodGet, "/api/v1/me/email", "")
	if !strings.Contains(res.Body.String(), `"email":""`) || !strings.Contains(res.Body.String(), `"invented":true`) ||
		!strings.Contains(res.Body.String(), `"can_change":true`) {
		t.Fatalf("an e-ID account's profile shows %s", res.Body.String())
	}
	address := "citizen-" + f.userID[:8] + "@example.org"
	id := f.startChange(t, token, address)
	if res := f.confirm(t, token, id, f.lastCode(t, address)); res.Code != http.StatusOK {
		t.Fatalf("the first address answered %d: %s", res.Code, res.Body.String())
	}
	for _, m := range f.mail {
		if m.to == invented {
			t.Fatalf("mail went to the invented address: %+v", m)
		}
	}
}

func TestWithoutARelayNothingIsAsked(t *testing.T) {
	f := newProfileFixture(t)
	token := f.freshSession(t)
	address := "relay-" + f.userID[:8] + "@example.org"

	f.relayFails = true
	wantCode(t, f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", `{"email":"`+address+`"}`),
		http.StatusBadGateway, "mail_failed", "a change while the relay is down")
	var rows int
	if err := f.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.email_verifications WHERE user_id = $1`, f.userID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("a code that never left was kept (%d rows, err %v)", rows, err)
	}
	// It did not leave, so asking again at once is not a resend.
	f.relayFails = false
	f.startChange(t, token, address)

	f.noRelay = true
	wantCode(t, f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", `{"email":"`+address+`"}`),
		http.StatusServiceUnavailable, "mail_unavailable", "a change with no relay")
	res := f.doWithSession(t, token, http.MethodGet, "/api/v1/me/email", "")
	if !strings.Contains(res.Body.String(), `"can_change":false`) || !strings.Contains(res.Body.String(), `"blocked":"mail_unavailable"`) {
		t.Errorf("the profile offers a change with no relay: %s", res.Body.String())
	}
}

func TestTheAddressHeldIsVerifiedByItsCodeThenRefused(t *testing.T) {
	f := newProfileFixture(t)
	token := f.freshSession(t)
	held := f.email(t)

	// Not yet proven: the account's own address is sent a code like any other.
	id := f.startChange(t, token, held)
	if res := f.confirm(t, token, id, f.lastCode(t, held)); res.Code != http.StatusOK {
		t.Fatalf("the right code for the held address answered %d: %s", res.Code, res.Body.String())
	}
	if got := f.email(t); got != held {
		t.Fatalf("verifying the held address changed it to %s", got)
	}
	res := f.doWithSession(t, token, http.MethodGet, "/api/v1/me/email", "")
	if !strings.Contains(res.Body.String(), `"verified":true`) {
		t.Fatalf("the held address is not shown verified: %s", res.Body.String())
	}

	// Proven: asking again is «that is the address the account already has».
	res = f.doWithSession(t, token, http.MethodPost, "/api/v1/me/email/start", fmt.Sprintf(`{"email":%q}`, held))
	wantCode(t, res, http.StatusBadRequest, "email_unchanged", "the proven held address")
}
