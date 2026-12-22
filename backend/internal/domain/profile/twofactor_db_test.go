/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package profile

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/totp"
	pqtotp "github.com/pquerna/otp/totp"
)

// Enrol, confirm with a code, read the recovery codes once, switch off with a
// code — and the session alone, or a stale one, is not enough for any of it.
func TestASecondFactorIsEnrolledConfirmedAndSwitchedOff(t *testing.T) {
	t.Setenv(security.EncryptionKeyEnv, "a key long enough for the second-factor test")
	security.ResetEncryptionKeyForTest()
	t.Cleanup(security.ResetEncryptionKeyForTest)
	f := newProfileFixture(t)
	ctx := context.Background()

	stale, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "password", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx,
		`UPDATE workspace.sessions SET created_at = NOW() - interval '1 hour'
		  WHERE token_hash = $1`, auth.HashSessionToken(stale)); err != nil {
		t.Fatal(err)
	}
	f.refusedForFreshSignIn(t, f.doWithSession(t, stale, http.MethodPost, "/api/v1/me/authentication/totp/setup", `{}`),
		"a second factor from an hour-old session")

	fresh, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "password", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	res := f.doWithSession(t, fresh, http.MethodPost, "/api/v1/me/authentication/totp/setup", `{}`)
	if res.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", res.Code, res.Body.String())
	}
	var setup struct {
		Secret string `json:"secret"`
		URI    string `json:"otpauth_uri"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &setup); err != nil || setup.Secret == "" || setup.URI == "" {
		t.Fatalf("setup answer: %s", res.Body.String())
	}

	if res := f.doWithSession(t, fresh, http.MethodPost, "/api/v1/me/authentication/totp/confirm", `{"code":"000000"}`); res.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong first code confirmed the factor: %d", res.Code)
	}
	code, err := pqtotp.GenerateCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	res = f.doWithSession(t, fresh, http.MethodPost, "/api/v1/me/authentication/totp/confirm", `{"code":"`+code+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", res.Code, res.Body.String())
	}
	var confirmed struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &confirmed); err != nil || len(confirmed.RecoveryCodes) != 10 {
		t.Fatalf("confirm answer: %s", res.Body.String())
	}

	// The secret at rest is not the one handed out.
	var stored string
	if err := f.pool.QueryRow(ctx, `SELECT secret FROM registry.user_totp WHERE user_id = $1`, f.userID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, totp.SealedPrefix) || strings.Contains(stored, setup.Secret) {
		t.Fatalf("the TOTP secret is stored in the clear: %q", stored)
	}

	// A second setup does not replace a confirmed factor, and a session
	// signed in by password alone does not even start one once the account
	// has a factor: a phished password must not enrol the attacker's own.
	if res := f.doWithSession(t, fresh, http.MethodPost, "/api/v1/me/authentication/totp/setup", `{}`); res.Code != http.StatusForbidden ||
		!strings.Contains(res.Body.String(), "second_factor_required") {
		t.Fatalf("setup over a confirmed factor from a password session: %d %s", res.Code, res.Body.String())
	}

	// The code that confirmed it is spent, so it cannot switch it off.
	if res := f.doWithSession(t, fresh, http.MethodPost, "/api/v1/me/authentication/totp/disable", `{"code":"`+code+`"}`); res.Code != http.StatusUnauthorized {
		t.Fatalf("a spent code switched the factor off: %d", res.Code)
	}
	res = f.doWithSession(t, fresh, http.MethodPost, "/api/v1/me/authentication/totp/disable",
		`{"code":"`+confirmed.RecoveryCodes[0]+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("disable with a recovery code: %d %s", res.Code, res.Body.String())
	}
	var left int
	if err := f.pool.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM registry.user_totp WHERE user_id = $1)
		      + (SELECT count(*) FROM registry.user_recovery_codes WHERE user_id = $1)`, f.userID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("%d rows of the second factor survived switching it off", left)
	}
}

// A new set of recovery codes takes a current code, replaces every old one and
// is shown once; with no second factor there is nothing to renew.
func TestRecoveryCodesAreRenewedOnlyWithACurrentCode(t *testing.T) {
	t.Setenv(security.EncryptionKeyEnv, "a key long enough for the second-factor test")
	security.ResetEncryptionKeyForTest()
	t.Cleanup(security.ResetEncryptionKeyForTest)
	f := newProfileFixture(t)
	ctx := context.Background()
	session, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "password", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	const path = "/api/v1/me/authentication/totp/recovery-codes"

	if res := f.doWithSession(t, session, http.MethodPost, path, `{"code":"123456"}`); res.Code != http.StatusConflict ||
		!strings.Contains(res.Body.String(), "second_factor_not_enabled") {
		t.Fatalf("renewing without a second factor: %d %s", res.Code, res.Body.String())
	}

	res := f.doWithSession(t, session, http.MethodPost, "/api/v1/me/authentication/totp/setup", `{}`)
	if res.Code != http.StatusOK {
		t.Fatalf("setup: %d %s", res.Code, res.Body.String())
	}
	var setup struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &setup); err != nil {
		t.Fatal(err)
	}
	// Confirmed with the previous step, so the current one is still unspent.
	now := time.Now()
	code := func(at time.Time) string {
		c, err := pqtotp.GenerateCode(setup.Secret, at)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	res = f.doWithSession(t, session, http.MethodPost, "/api/v1/me/authentication/totp/confirm", `{"code":"`+code(now.Add(-30*time.Second))+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", res.Code, res.Body.String())
	}
	var confirmed struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &confirmed); err != nil || len(confirmed.RecoveryCodes) != auth.RecoveryCodeCount {
		t.Fatalf("confirm answer: %s", res.Body.String())
	}

	// No code, a wrong one: refused, and the old codes stand.
	for _, body := range []string{`{}`, `{"code":"000000"}`, `{"code":"AAAA-BBBB-CCCC-DDDD"}`} {
		if res := f.doWithSession(t, session, http.MethodPost, path, body); res.Code != http.StatusUnauthorized ||
			!strings.Contains(res.Body.String(), auth.SecondFactorInvalid) {
			t.Fatalf("renewing with %s answered %d %s", body, res.Code, res.Body.String())
		}
	}

	res = f.doWithSession(t, session, http.MethodPost, path, `{"code":"`+code(now)+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("renew: %d %s", res.Code, res.Body.String())
	}
	var renewed struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &renewed); err != nil || len(renewed.RecoveryCodes) != auth.RecoveryCodeCount {
		t.Fatalf("renew answer: %s", res.Body.String())
	}
	var stored int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*) FROM registry.user_recovery_codes WHERE user_id = $1 AND used_at IS NULL`, f.userID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != auth.RecoveryCodeCount {
		t.Fatalf("%d unused codes stored, want %d", stored, auth.RecoveryCodeCount)
	}

	// An old code no longer works anywhere; a new one does, once.
	if ok, err := auth.VerifySecondFactor(ctx, f.pool, f.userID, confirmed.RecoveryCodes[1]); err != nil || ok {
		t.Fatalf("an old recovery code still verifies (%v)", err)
	}
	res = f.doWithSession(t, session, http.MethodPost, path, `{"code":"`+renewed.RecoveryCodes[0]+`"}`)
	if res.Code != http.StatusOK {
		t.Fatalf("renewing with a new recovery code: %d %s", res.Code, res.Body.String())
	}
	if ok, err := auth.VerifySecondFactor(ctx, f.pool, f.userID, renewed.RecoveryCodes[1]); err != nil || ok {
		t.Fatalf("a code of the replaced set still verifies (%v)", err)
	}
}
