/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/totp"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	pqtotp "github.com/pquerna/otp/totp"
)

// seedTOTPAccount is a password account with a confirmed TOTP and one
// recovery code, ready to sign in.
func seedTOTPAccount(t *testing.T, pool *pgxpool.Pool) (email, secret, recovery string) {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	email = "totp-" + suffix + "@example.mn"
	hash, err := auth.HashPassword("Password123!")
	if err != nil {
		t.Fatal(err)
	}
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,$2,$3) RETURNING id::text`,
		email, hash, "TOTP "+suffix).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID) })

	secret, _, err = totp.NewSecret("Test", email)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.user_totp (user_id, secret, confirmed_at) VALUES ($1::uuid, $2, NOW())`,
		userID, secret); err != nil {
		t.Fatal(err)
	}
	codes, err := auth.NewRecoveryCodes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.user_recovery_codes (user_id, code_hash) VALUES ($1::uuid, $2)`,
		userID, auth.HashRecoveryCode(codes[0])); err != nil {
		t.Fatal(err)
	}
	return email, secret, codes[0]
}

func secondFactorHandlers(pool *pgxpool.Pool) *auth.Handlers {
	return auth.New(auth.Deps{
		DB:        pool,
		Sessions:  auth.NewSessionStore(pool, time.Hour),
		Suspended: memo.New[bool](auth.SuspendedTTL),
	})
}

func post(t *testing.T, handler http.HandlerFunc, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Origin", "https://nexus.invalid")
	recorder := httptest.NewRecorder()
	handler(recorder, request)
	answer := map[string]any{}
	_ = json.Unmarshal(recorder.Body.Bytes(), &answer)
	return recorder, answer
}

func passwordHalf(t *testing.T, h *auth.Handlers, email string) string {
	t.Helper()
	recorder, answer := post(t, h.HandleLogin, "/api/v1/auth/login",
		`{"email":"`+email+`","password":"Password123!"}`)
	if recorder.Code != http.StatusOK || answer["second_factor_required"] != true {
		t.Fatalf("a TOTP account was not asked for a code: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(recorder.Result().Cookies()) != 0 {
		t.Fatal("the password alone set a cookie on an account with a second factor")
	}
	challenge, _ := answer["challenge"].(string)
	if challenge == "" {
		t.Fatal("no challenge to finish the sign-in with")
	}
	return challenge
}

func TestAPasswordAloneDoesNotSignInAnAccountWithTOTP(t *testing.T) {
	pool := openPool(t)
	h := secondFactorHandlers(pool)
	email, secret, _ := seedTOTPAccount(t, pool)
	challenge := passwordHalf(t, h, email)

	// A wrong code is refused and the challenge stays usable.
	recorder, answer := post(t, h.HandleLoginSecondFactor, "/api/v1/auth/login/second-factor",
		`{"challenge":"`+challenge+`","code":"000000"}`)
	if recorder.Code != http.StatusUnauthorized || answer["code"] != auth.SecondFactorInvalid {
		t.Fatalf("a wrong code: %d %s", recorder.Code, recorder.Body.String())
	}

	code, err := pqtotp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	recorder, answer = post(t, h.HandleLoginSecondFactor, "/api/v1/auth/login/second-factor",
		`{"challenge":"`+challenge+`","code":"`+code+`"}`)
	if recorder.Code != http.StatusOK || answer["expires_at"] == nil {
		t.Fatalf("the right code did not sign in: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(recorder.Result().Cookies()) == 0 {
		t.Fatal("the finished sign-in set no session cookie")
	}

	// The challenge is spent, and the same code does not work twice.
	recorder, answer = post(t, h.HandleLoginSecondFactor, "/api/v1/auth/login/second-factor",
		`{"challenge":"`+challenge+`","code":"`+code+`"}`)
	if recorder.Code != http.StatusUnauthorized || answer["code"] != auth.LoginChallengeExpired {
		t.Fatalf("a spent challenge: %d %s", recorder.Code, recorder.Body.String())
	}
	again := passwordHalf(t, h, email)
	recorder, _ = post(t, h.HandleLoginSecondFactor, "/api/v1/auth/login/second-factor",
		`{"challenge":"`+again+`","code":"`+code+`"}`)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("a TOTP code was accepted twice: %d", recorder.Code)
	}
}

func TestARecoveryCodeSignsInOnce(t *testing.T) {
	pool := openPool(t)
	h := secondFactorHandlers(pool)
	email, _, recovery := seedTOTPAccount(t, pool)

	// Typed in lower case and without its dashes, as somebody reading it off
	// paper might.
	typed := strings.ToLower(strings.ReplaceAll(recovery, "-", ""))
	recorder, _ := post(t, h.HandleLoginSecondFactor, "/api/v1/auth/login/second-factor",
		`{"challenge":"`+passwordHalf(t, h, email)+`","code":"`+typed+`"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("a recovery code did not sign in: %d %s", recorder.Code, recorder.Body.String())
	}
	recorder, _ = post(t, h.HandleLoginSecondFactor, "/api/v1/auth/login/second-factor",
		`{"challenge":"`+passwordHalf(t, h, email)+`","code":"`+recovery+`"}`)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("a recovery code was accepted twice: %d", recorder.Code)
	}
}

// Five wrong codes lock the account, the same as five wrong passwords, and the
// right password does not clear the count while a code is still owed.
func TestGuessingCodesLocksTheAccount(t *testing.T) {
	pool := openPool(t)
	h := secondFactorHandlers(pool)
	email, _, _ := seedTOTPAccount(t, pool)

	for i := 0; i < 5; i++ {
		challenge := passwordHalf(t, h, email)
		recorder, _ := post(t, h.HandleLoginSecondFactor, "/api/v1/auth/login/second-factor",
			`{"challenge":"`+challenge+`","code":"000000"}`)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("guess %d: %d", i, recorder.Code)
		}
	}
	recorder, _ := post(t, h.HandleLogin, "/api/v1/auth/login",
		`{"email":"`+email+`","password":"Password123!"}`)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("a locked account was let past its password: %d %s", recorder.Code, recorder.Body.String())
	}
}
