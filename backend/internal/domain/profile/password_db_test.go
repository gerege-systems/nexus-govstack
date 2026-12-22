/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The caller's own password. Once there is one, the current one is the whole
 * gate: get it wrong and nothing changes; get it right and the old one stops
 * working. Before there is one (an account e-ID opened), the first is set
 * without it — there is nothing to ask for — but only by a session a fresh
 * e-ID sign-in opened.
 */

package profile

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

func TestChangePasswordRequiresTheCurrentOne(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()

	hash, err := security.HashPassword("first-password-1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2, password_set_at = NOW() WHERE id = $1`, f.userID, hash); err != nil {
		t.Fatalf("seed a known password: %v", err)
	}

	if res := f.do(t, http.MethodPost, "/api/v1/me/authentication/password",
		`{"current":"not-it-at-all","next":"second-password-5678"}`); res.Code != http.StatusUnauthorized {
		t.Fatalf("a wrong current password answered %d, want 401: %s", res.Code, res.Body.String())
	}

	if res := f.do(t, http.MethodPost, "/api/v1/me/authentication/password",
		`{"current":"first-password-1234","next":"short"}`); res.Code != http.StatusBadRequest {
		t.Fatalf("a too-short password answered %d, want 400: %s", res.Code, res.Body.String())
	}

	if res := f.do(t, http.MethodPost, "/api/v1/me/authentication/password",
		`{"current":"first-password-1234","next":"second-password-5678"}`); res.Code != http.StatusOK {
		t.Fatalf("changing the password answered %d: %s", res.Code, res.Body.String())
	}

	var newHash string
	if err := f.pool.QueryRow(ctx,
		`SELECT password_hash FROM registry.users WHERE id = $1`, f.userID).Scan(&newHash); err != nil {
		t.Fatal(err)
	}
	if !security.CheckPasswordHash("second-password-5678", newHash) {
		t.Fatalf("the stored hash does not match the new password")
	}
	if security.CheckPasswordHash("first-password-1234", newHash) {
		t.Fatalf("the old password still works")
	}
}

func TestChangePasswordRevokesOnlyTheOtherSessions(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()

	hash, err := security.HashPassword("first-password-1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2, password_set_at = NOW() WHERE id = $1`, f.userID, hash); err != nil {
		t.Fatalf("seed a known password: %v", err)
	}

	kept, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "password", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatalf("create the session making the request: %v", err)
	}
	other, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "password", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatalf("create the other session: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/me/authentication/password",
		strings.NewReader(`{"current":"first-password-1234","next":"second-password-5678"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+kept)
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("changing the password answered %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := f.sessions.Resolve(ctx, kept); err != nil {
		t.Errorf("the session making the request no longer resolves: %v", err)
	}
	if _, err := f.sessions.Resolve(ctx, other); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Errorf("the other session still resolves (err = %v), want it revoked", err)
	}
}

// doWithSession makes a request carrying a session token, the way the browser's
// cookie or a native client's bearer would.
func (f *profileFixture) doWithSession(t *testing.T, token, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	return rec
}

// refusedForFreshSignIn asserts the answer a first password gets without a
// fresh strong sign-in: 403 with the code the profile screen keys on, and no
// password written.
func (f *profileFixture) refusedForFreshSignIn(t *testing.T, res *httptest.ResponseRecorder, what string) {
	t.Helper()
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), FreshSignInRequiredCode) {
		t.Fatalf("%s answered %d, want 403 %s: %s", what, res.Code, FreshSignInRequiredCode, res.Body.String())
	}
	var set bool
	if err := f.pool.QueryRow(context.Background(),
		`SELECT password_set_at IS NOT NULL FROM registry.users WHERE id = $1`, f.userID).Scan(&set); err != nil {
		t.Fatal(err)
	}
	if set {
		t.Fatalf("%s still recorded a password", what)
	}
}

// An account e-ID opened has no password anybody was told (password_set_at is
// NULL). Its first one is set without a current one — but only by a session
// that e-ID opened a few minutes ago. A session that is merely still alive is
// what a stolen cookie is, and it must not be able to give the account a
// password the thief chose.
func TestAFirstPasswordNeedsAFreshEIDSignIn(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()
	const body = `{"current":"","next":"first-password-1234"}`

	f.refusedForFreshSignIn(t, f.do(t, http.MethodPost, "/api/v1/me/authentication/password", body),
		"a first password with no session token")

	stale, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "eid", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx,
		`UPDATE workspace.sessions SET created_at = NOW() - make_interval(secs => $2::float8) WHERE token_hash = $1`,
		auth.HashSessionToken(stale), (FirstPasswordSignInWindow + time.Minute).Seconds()); err != nil {
		t.Fatalf("age the session: %v", err)
	}
	f.refusedForFreshSignIn(t, f.doWithSession(t, stale, http.MethodPost, "/api/v1/me/authentication/password", body),
		"a first password from an e-ID session older than the window")

	pin, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "staff-pin", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	f.refusedForFreshSignIn(t, f.doWithSession(t, pin, http.MethodPost, "/api/v1/me/authentication/password", body),
		"a first password from a fresh staff-PIN session")

	fresh, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "eid", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if res := f.doWithSession(t, fresh, http.MethodPost, "/api/v1/me/authentication/password", body); res.Code != http.StatusOK {
		t.Fatalf("setting a first password from a fresh e-ID session answered %d: %s", res.Code, res.Body.String())
	}
	var set bool
	if err := f.pool.QueryRow(ctx,
		`SELECT password_set_at IS NOT NULL FROM registry.users WHERE id = $1`, f.userID).Scan(&set); err != nil || !set {
		t.Fatalf("password_set_at was not recorded (set=%v, err=%v)", set, err)
	}

	if res := f.do(t, http.MethodPost, "/api/v1/me/authentication/password",
		`{"current":"","next":"second-password-5678"}`); res.Code != http.StatusUnauthorized {
		t.Fatalf("a second change without the current password answered %d, want 401: %s", res.Code, res.Body.String())
	}
}

// A username is the caller's own, in the column's shape, and unique.
func TestAUsernameIsSavedAndUnique(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()

	if res := f.do(t, http.MethodPut, "/api/v1/me/username", `{"username":"has@sign"}`); res.Code != http.StatusBadRequest {
		t.Fatalf("a username with @ answered %d, want 400: %s", res.Code, res.Body.String())
	}
	if res := f.do(t, http.MethodPut, "/api/v1/me/username", `{"username":"  Bat.Erdene "}`); res.Code != http.StatusOK {
		t.Fatalf("saving a username answered %d: %s", res.Code, res.Body.String())
	}
	var stored string
	if err := f.pool.QueryRow(ctx, `SELECT COALESCE(username, '') FROM registry.users WHERE id = $1`, f.userID).Scan(&stored); err != nil || stored != "bat.erdene" {
		t.Fatalf("stored username = %q (err %v), want bat.erdene", stored, err)
	}
	// Somebody else already holding it is a 409, not a 500.
	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET username = NULL WHERE id = $1`, f.userID); err != nil {
		t.Fatal(err)
	}
	var other string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name, username) VALUES ($1, 'x', 'Other', 'bat.erdene') RETURNING id::text`,
		"other-"+f.userID+"@username.test").Scan(&other); err != nil {
		t.Fatalf("seed the other holder: %v", err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, other) })
	if res := f.do(t, http.MethodPut, "/api/v1/me/username", `{"username":"bat.erdene"}`); res.Code != http.StatusConflict {
		t.Fatalf("a taken username answered %d, want 409: %s", res.Code, res.Body.String())
	}
}

// A password change ends the OAuth2 grants issued for this person, in every
// workspace they hold one in — a 30-day refresh chain obtained before the
// change is exactly what the change is meant to end. Somebody else's token is
// left alone.
func TestChangePasswordRevokesTheCallersOAuthTokens(t *testing.T) {
	f := newProfileFixture(t)
	ctx := context.Background()

	hash, err := security.HashPassword("first-password-1234")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx,
		`UPDATE registry.users SET password_hash = $2, password_set_at = NOW() WHERE id = $1`, f.userID, hash); err != nil {
		t.Fatalf("seed a known password: %v", err)
	}
	if _, err := f.pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2)`, f.otherID, f.userID); err != nil {
		t.Fatalf("membership in the second workspace: %v", err)
	}
	var bystander string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Bystander') RETURNING id::text`,
		"bystander-"+f.userID+"@password.test").Scan(&bystander); err != nil {
		t.Fatalf("seed the bystander: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, bystander)
	})

	// A client in each workspace, each holding a refresh token issued in
	// that workspace — the workspace the row really has.
	store := oauthserver.NewStore(f.pool)
	issue := func(workspaceID, userID string) string {
		t.Helper()
		client, err := store.CreateClient(ctx, &oauthserver.Client{
			WorkspaceID: workspaceID, ClientID: "app_pw_" + oauthserver.NewIdentifier(8), ClientName: "Password test",
			ClientType: "confidential", RedirectURIs: []string{"https://client.test/cb"},
			GrantTypes: oauthserver.SupportedGrantTypes, Scopes: []string{"openid", "offline_access"},
		}, oauthserver.HashSecret("sec_"+oauthserver.NewIdentifier(16)), f.userID)
		if err != nil {
			t.Fatalf("create client: %v", err)
		}
		uid := userID
		saved, err := store.SaveToken(ctx, &oauthserver.Token{
			TokenHash: oauthserver.HashSecret(oauthserver.NewIdentifier(32)), TokenType: "refresh",
			ClientID: client.ClientID, WorkspaceID: workspaceID, UserID: &uid,
			Scopes: []string{"openid", "offline_access"}, ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("save token: %v", err)
		}
		return saved.ID
	}
	here := issue(f.workspaceID, f.userID)
	elsewhere := issue(f.otherID, f.userID)
	theirs := issue(f.workspaceID, bystander)

	kept, _, err := f.sessions.Create(ctx, f.userID, f.workspaceID, "password", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if res := f.doWithSession(t, kept, http.MethodPost, "/api/v1/me/authentication/password",
		`{"current":"first-password-1234","next":"second-password-5678"}`); res.Code != http.StatusOK {
		t.Fatalf("changing the password answered %d: %s", res.Code, res.Body.String())
	}

	revoked := func(id string) bool {
		t.Helper()
		var gone bool
		if err := f.pool.QueryRow(ctx,
			`SELECT revoked_at IS NOT NULL FROM workspace.oauth2_tokens WHERE id = $1`, id).Scan(&gone); err != nil {
			t.Fatal(err)
		}
		return gone
	}
	if !revoked(here) {
		t.Error("the caller's refresh token in this workspace survived the password change")
	}
	if !revoked(elsewhere) {
		t.Error("the caller's refresh token in their other workspace survived the password change")
	}
	if revoked(theirs) {
		t.Error("somebody else's refresh token was revoked by this person's password change")
	}
}
