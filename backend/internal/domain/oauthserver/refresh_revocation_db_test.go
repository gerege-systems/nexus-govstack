/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A refresh chain is the person's authority carried into another system, and
 * it ends when theirs does: a password change, "sign out everywhere", or an
 * account that is no longer active. Rotation keeps a chain alive for as long
 * as a client keeps refreshing, so without these a token taken before the
 * change outlives it indefinitely.
 */

package oauthserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
)

// refreshTokenFor runs the code flow and returns the refresh token it issued.
func (f *fixture) refreshTokenFor(t *testing.T) string {
	t.Helper()
	code := f.codeFromRedirect(t)
	_, body := f.token(t, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {f.client.RedirectURIs[0]},
		"code_verifier": {f.verifier},
	})
	refresh, _ := body["refresh_token"].(string)
	if refresh == "" {
		t.Fatal("no refresh token")
	}
	return refresh
}

func (f *fixture) refreshIsRefused(t *testing.T, refresh, why string) {
	t.Helper()
	status, body := f.token(t, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
	})
	if status == 200 {
		t.Fatalf("a refresh was accepted after %s", why)
	}
	if body["error"] != "invalid_grant" {
		t.Errorf("after %s the refresh answered %v, want invalid_grant", why, body["error"])
	}
}

// What profile.HandleChangePassword calls once the new password is saved.
func TestAPasswordChangeEndsTheRefreshChain(t *testing.T) {
	f := newFixture(t)
	refresh := f.refreshTokenFor(t)

	// A session names a workspace the person belongs to
	// (sessions_membership_fk); newFixture makes the user but no membership.
	if _, err := f.pool.Exec(context.Background(),
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2)`, f.workspaceID, f.userID); err != nil {
		t.Fatalf("membership: %v", err)
	}
	sessions := auth.NewSessionStore(f.pool, 0)
	kept, _, err := sessions.Create(context.Background(), f.userID, f.workspaceID, "password", "test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.RevokeOthersForUser(context.Background(), f.userID, auth.HashSessionToken(kept)); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	f.refreshIsRefused(t, refresh, "a password change")
}

// What auth.HandleLogoutEverywhere calls.
func TestSigningOutEverywhereEndsTheRefreshChain(t *testing.T) {
	f := newFixture(t)
	refresh := f.refreshTokenFor(t)

	if _, err := auth.NewSessionStore(f.pool, 0).RevokeAllForUser(context.Background(), f.userID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	f.refreshIsRefused(t, refresh, "signing out everywhere")
}

// A live, unexpired, never-replayed refresh token still stops working when the
// account behind it is deactivated — and does not come back with the account.
func TestADeactivatedAccountCannotRefresh(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	refresh := f.refreshTokenFor(t)

	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET active = FALSE WHERE id = $1`, f.userID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	f.refreshIsRefused(t, refresh, "the account was deactivated")

	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET active = TRUE WHERE id = $1`, f.userID); err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	f.refreshIsRefused(t, refresh, "the account was deactivated and reactivated")
}

// A code is good for minutes, and what ends the tokens ends it too: exchanged
// afterwards it would open a new refresh chain, or sign the person in with an
// id_token.
func TestACodeEndsWithWhatItWasIssuedOn(t *testing.T) {
	ctx := context.Background()
	for why, end := range map[string]func(f *fixture) error{
		"signing out everywhere": func(f *fixture) error {
			_, err := auth.NewSessionStore(f.pool, 0).RevokeAllForUser(ctx, f.userID)
			return err
		},
		"a password change": func(f *fixture) error {
			_, err := auth.NewSessionStore(f.pool, 0).RevokeOthersForUser(ctx, f.userID, auth.HashSessionToken("the-one-kept"))
			return err
		},
		"the account was deactivated": func(f *fixture) error {
			_, err := f.pool.Exec(ctx, `UPDATE registry.users SET active = FALSE WHERE id = $1`, f.userID)
			return err
		},
		"the person withdrew their consent": func(f *fixture) error {
			return NewStore(f.pool).Withdraw(ctx, f.workspaceID, f.userID, f.client.ClientID)
		},
	} {
		t.Run(why, func(t *testing.T) {
			f := newFixture(t)
			code := f.codeFromRedirect(t)
			if err := end(f); err != nil {
				t.Fatal(err)
			}
			status, body := f.token(t, url.Values{
				"grant_type":    {"authorization_code"},
				"code":          {code},
				"redirect_uri":  {f.client.RedirectURIs[0]},
				"code_verifier": {f.verifier},
			})
			if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
				t.Errorf("the code answered %d %v, want invalid_grant", status, body["error"])
			}
		})
	}
}

// An access token outlives a deactivation by up to an hour, and nothing revokes
// it. The two endpoints a relying party reads it through both look at the
// account as it is now, so the hour is not an hour of the deactivated person
// still signed in somewhere.
func TestADeactivatedAccountsAccessTokenIsDead(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	code := f.codeFromRedirect(t)
	_, body := f.token(t, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {f.client.RedirectURIs[0]},
		"code_verifier": {f.verifier},
	})
	accessToken, _ := body["access_token"].(string)
	if accessToken == "" {
		t.Fatal("no access token")
	}
	if f.userinfoStatus(t, accessToken) != http.StatusOK || !f.introspect(t, accessToken) {
		t.Fatal("a freshly issued token is refused before the account is touched")
	}

	if _, err := f.pool.Exec(ctx, `UPDATE registry.users SET active = FALSE WHERE id = $1`, f.userID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if status := f.userinfoStatus(t, accessToken); status != http.StatusUnauthorized {
		t.Errorf("userinfo answered %d for a deactivated account, want 401", status)
	}
	if f.introspect(t, accessToken) {
		t.Error("introspection reports a deactivated account's token active")
	}
}

// userinfoStatus is the status the UserInfo endpoint answers a bearer token.
func (f *fixture) userinfoStatus(t *testing.T, accessToken string) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/oauth2/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	rec := httptest.NewRecorder()
	f.provider.HandleUserInfo(rec, req)
	return rec.Code
}

// A client registered without refresh_token gets none at sign-in, and one it
// holds from before its grants were narrowed is refused: narrowing the
// registration is how an operator ends a client's standing access.
func TestAClientWithoutTheRefreshGrantGetsNoRefreshToken(t *testing.T) {
	f := newFixture(t, func(c *Client) {
		c.GrantTypes = []string{"authorization_code"}
	})

	code := f.codeFromRedirect(t)
	status, body := f.token(t, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {f.client.RedirectURIs[0]},
		"code_verifier": {f.verifier},
	})
	if status != http.StatusOK {
		t.Fatalf("code exchange answered %d: %v", status, body)
	}
	if _, minted := body["refresh_token"]; minted {
		t.Error("a refresh token was minted for a client that cannot use one")
	}

	status, body = f.token(t, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {"grt_" + NewIdentifier(48)},
	})
	if status != http.StatusBadRequest || body["error"] != "unauthorized_client" {
		t.Errorf("the refresh grant answered %d %v, want unauthorized_client", status, body["error"])
	}
}
