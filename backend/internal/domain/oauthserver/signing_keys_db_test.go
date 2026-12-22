/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// isolateSigningKeys runs a test against an empty key table and restores the
// deployment's keys afterwards. The table is one row per deployment, so a test
// that rotated in place would leave the shared test database signing with a
// key nothing else expects.
func isolateSigningKeys(t *testing.T, f *fixture) {
	t.Helper()
	ctx := context.Background()
	rows, err := f.pool.Query(ctx, `SELECT kid, algorithm, private_key_pem, public_key_pem, active, created_at, retired_at FROM registry.oauth2_signing_keys`)
	if err != nil {
		t.Fatalf("save keys: %v", err)
	}
	type row struct {
		kid, alg, priv, pub string
		active              bool
		created             time.Time
		retired             *time.Time
	}
	var saved []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.kid, &r.alg, &r.priv, &r.pub, &r.active, &r.created, &r.retired); err != nil {
			t.Fatalf("save keys: %v", err)
		}
		saved = append(saved, r)
	}
	rows.Close()
	if _, err := f.pool.Exec(ctx, `DELETE FROM registry.oauth2_signing_keys`); err != nil {
		t.Fatalf("clear keys: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = f.pool.Exec(ctx, `DELETE FROM registry.oauth2_signing_keys`)
		for _, r := range saved {
			_, _ = f.pool.Exec(ctx, `
				INSERT INTO registry.oauth2_signing_keys (kid, algorithm, private_key_pem, public_key_pem, active, created_at, retired_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7)`, r.kid, r.alg, r.priv, r.pub, r.active, r.created, r.retired)
		}
	})
}

func TestSigningKeyIsStoredSealedAndRotationKeepsTheOldKeyPublished(t *testing.T) {
	withEncryptionKey(t, "db-test-signing-key-passphrase")
	f := newFixture(t)
	isolateSigningKeys(t, f)
	ctx := context.Background()

	first, err := f.provider.store.ActiveSigningKey(ctx)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	var stored string
	if err := f.pool.QueryRow(ctx,
		`SELECT private_key_pem FROM registry.oauth2_signing_keys WHERE kid = $1`, first.KID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, sealedPrefix) {
		t.Fatalf("a new key was stored unsealed: %.20q", stored)
	}

	rotation, err := f.provider.store.RotateSigningKey(ctx)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if len(rotation.RetiredKID) != 1 || rotation.RetiredKID[0] != first.KID {
		t.Fatalf("rotation retired %v, want [%s]", rotation.RetiredKID, first.KID)
	}
	active, err := f.provider.store.ActiveSigningKey(ctx)
	if err != nil || active.KID != rotation.NewKID {
		t.Fatalf("active key after rotation = %v (%v), want %s", active, err, rotation.NewKID)
	}

	jwks, err := f.provider.store.PublicKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	published := map[string]bool{}
	for _, k := range jwks {
		published[k["kid"].(string)] = true
	}
	if !published[first.KID] || !published[rotation.NewKID] {
		t.Fatalf("JWKS after rotation publishes %v; both keys must be there", published)
	}

	// Past the grace, the retired key is withdrawn.
	if _, err := f.pool.Exec(ctx,
		`UPDATE registry.oauth2_signing_keys SET retired_at = NOW() - $2::interval WHERE kid = $1`,
		first.KID, (retiredKeyGrace + time.Hour).String()); err != nil {
		t.Fatal(err)
	}
	jwks, _ = f.provider.store.PublicKeys(ctx)
	for _, k := range jwks {
		if k["kid"] == first.KID {
			t.Error("a key retired past its grace is still in the JWKS")
		}
	}
}

func TestALegacyPlaintextKeyIsSealedOnRead(t *testing.T) {
	withEncryptionKey(t, "")
	f := newFixture(t)
	isolateSigningKeys(t, f)
	ctx := context.Background()

	// Written the way the provider wrote keys before 00116.
	legacy, err := f.provider.store.ActiveSigningKey(ctx)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	withEncryptionKey(t, "db-test-signing-key-passphrase")
	sealedCount, err := f.provider.store.SealLegacySigningKeys(ctx)
	if err != nil || sealedCount != 1 {
		t.Fatalf("sealed %d keys (%v), want 1", sealedCount, err)
	}
	reloaded, err := f.provider.store.ActiveSigningKey(ctx)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.KID != legacy.KID || !reloaded.Private.Equal(legacy.Private) {
		t.Fatal("sealing changed the key")
	}
}

// The developer portal reads the key list on a workspace-bound connection, and the
// workspace role holds no grant on the table.
func TestTheWorkspaceRoleListsSigningKeysThroughTheFunction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.provider.store.ActiveSigningKey(ctx); err != nil {
		t.Fatalf("generate: %v", err)
	}
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.oauth2_signing_keys_public()`).Scan(&n); err != nil || n == 0 {
		t.Fatalf("the workspace role could not list the published keys: %d %v", n, err)
	}
}

// Two refreshes with the same token at once: exactly one gets a new token set.
func TestConcurrentRefreshesWithOneTokenYieldOneWinner(t *testing.T) {
	f := newFixture(t)
	code := f.codeFromRedirect(t)
	_, body := f.token(t, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {f.client.RedirectURIs[0]}, "code_verifier": {f.verifier},
	})
	refresh, _ := body["refresh_token"].(string)
	if refresh == "" {
		t.Fatal("no refresh token")
	}

	const racers = 8
	var wg sync.WaitGroup
	statuses := make(chan int, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, _ := f.token(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
			statuses <- status
		}()
	}
	wg.Wait()
	close(statuses)
	won := 0
	for s := range statuses {
		if s == http.StatusOK {
			won++
		}
	}
	if won != 1 {
		t.Fatalf("%d concurrent refreshes succeeded with one token; want exactly 1", won)
	}
}

// A client may not revoke another client's token, nor learn anything about one
// issued in another workspace. Introspection within one workspace is
// allowed to a confidential client — the resource server behind that
// workspace's SPA — and refused to a public one.
func TestAnotherClientsTokenCannotBeRevokedOrIntrospected(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	code := f.codeFromRedirect(t)
	_, body := f.token(t, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {f.client.RedirectURIs[0]}, "code_verifier": {f.verifier},
	})
	accessToken, _ := body["access_token"].(string)

	var elsewhere string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ('oauth-' || substr(gen_random_uuid()::text, 1, 8), 'Elsewhere')
		 RETURNING id::text`).Scan(&elsewhere); err != nil {
		t.Fatalf("second workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, elsewhere)
	})

	newClient := func(workspaceID, kind string) (*Client, string) {
		secret := ""
		hash := ""
		if kind == clientTypeConfidential {
			secret = "sec_" + NewIdentifier(48)
			hash = HashSecret(secret)
		}
		c, err := f.provider.store.CreateClient(ctx, &Client{
			WorkspaceID: workspaceID, ClientID: "app_other_" + NewIdentifier(8), ClientName: "Other",
			ClientType: kind, RedirectURIs: []string{"https://other.test/cb"},
			GrantTypes: SupportedGrantTypes, Scopes: []string{"openid"},
		}, hash, f.userID)
		if err != nil {
			t.Fatalf("other client: %v", err)
		}
		return c, secret
	}

	post := func(path string, handler http.HandlerFunc, clientID, secret string) *httptest.ResponseRecorder {
		form := url.Values{"token": {accessToken}, "client_id": {clientID}}
		if secret != "" {
			form.Set("client_secret", secret)
		}
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec
	}

	foreign, foreignSecret := newClient(elsewhere, clientTypeConfidential)
	if rec := post("/oauth2/introspect", f.provider.HandleIntrospect, foreign.ClientID, foreignSecret); !strings.Contains(rec.Body.String(), `"active":false`) {
		t.Errorf("another workspace's client introspected the token: %s", rec.Body.String())
	}
	if rec := post("/oauth2/revoke", f.provider.HandleRevoke, foreign.ClientID, foreignSecret); rec.Code != http.StatusOK {
		t.Errorf("revoke answered %d; an unknown token is still a 200", rec.Code)
	}

	sibling, siblingSecret := newClient(f.workspaceID, clientTypeConfidential)
	if rec := post("/oauth2/introspect", f.provider.HandleIntrospect, sibling.ClientID, siblingSecret); !strings.Contains(rec.Body.String(), `"active":true`) {
		t.Errorf("a confidential client of the same workspace could not introspect: %s", rec.Body.String())
	}
	if rec := post("/oauth2/revoke", f.provider.HandleRevoke, sibling.ClientID, siblingSecret); rec.Code != http.StatusOK {
		t.Errorf("revoke answered %d", rec.Code)
	}

	public, _ := newClient(f.workspaceID, clientTypePublic)
	if rec := post("/oauth2/introspect", f.provider.HandleIntrospect, public.ClientID, ""); strings.Contains(rec.Body.String(), `"active":true`) {
		t.Errorf("a public client introspected a sibling's token: %s", rec.Body.String())
	}

	if !f.introspect(t, accessToken) {
		t.Error("another client revoked the token")
	}
}

// A refresh whose new tokens cannot be stored leaves the old refresh token
// live: the retirement and the save are one transaction.
func TestAFailedRotationKeepsTheOldRefreshTokenLive(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	code := f.codeFromRedirect(t)
	_, body := f.token(t, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {f.client.RedirectURIs[0]}, "code_verifier": {f.verifier},
	})
	refresh, _ := body["refresh_token"].(string)
	old, err := f.provider.store.GetToken(ctx, refresh, tokenTypeRefresh)
	if err != nil {
		t.Fatalf("read the refresh token: %v", err)
	}

	// workspace_id is a uuid column: this row cannot be inserted.
	broken := &Token{
		TokenHash: HashSecret("gat_" + NewIdentifier(48)), TokenType: tokenTypeAccess,
		ClientID: f.client.ClientID, WorkspaceID: "not-a-uuid", Scopes: []string{"openid"},
		ExpiresAt: time.Now().Add(time.Minute),
	}
	if _, err := f.provider.store.RotateRefreshToken(ctx, old.ID, broken, nil); err == nil {
		t.Fatal("a rotation with an unstorable token succeeded")
	}

	again, err := f.provider.store.GetToken(ctx, refresh, tokenTypeRefresh)
	if err != nil {
		t.Fatal(err)
	}
	if again.RevokedAt != nil {
		t.Fatal("the old refresh token was retired although its successor was never stored")
	}
	if status, _ := f.token(t, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}); status != http.StatusOK {
		t.Errorf("the kept refresh token no longer refreshes: %d", status)
	}
}

// auth_time is when the session was created, not when the token was minted.
func TestIDTokenAuthTimeIsTheSessionsAuthenticationTime(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	authenticated := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	// A session in a workspace needs the membership it hangs off
	// (sessions_membership_fk); the fixture's user is not a member by default.
	if _, err := f.pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)
		 ON CONFLICT (workspace_id, user_id) DO NOTHING`, f.workspaceID, f.userID); err != nil {
		t.Fatalf("membership: %v", err)
	}
	token := "auth-time-session-" + NewIdentifier(16)
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, created_at, expires_at)
		VALUES ($1, $2, $3, $4, NOW() + interval '1 hour')`,
		auth.HashSessionToken(token), f.userID, f.workspaceID, authenticated); err != nil {
		t.Fatalf("session: %v", err)
	}
	t.Cleanup(func() {
		_, _ = f.pool.Exec(context.Background(), `DELETE FROM workspace.sessions WHERE token_hash = $1`, auth.HashSessionToken(token))
	})

	req := httptest.NewRequest(http.MethodGet, "/oauth2/auth", nil)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	got := f.provider.sessionAuthTime(req)
	if got == nil || !got.Equal(authenticated) {
		t.Fatalf("session auth time = %v, want %v", got, authenticated)
	}
}

// Withdrawing consent and revoking its tokens is one statement: both happen,
// and withdrawing a grant that is not there revokes nothing.
func TestWithdrawingConsentRevokesItsTokensTogether(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	code := f.codeFromRedirect(t)
	_, body := f.token(t, url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {f.client.RedirectURIs[0]}, "code_verifier": {f.verifier},
	})
	accessToken, _ := body["access_token"].(string)

	if err := f.provider.store.WithdrawConsent(ctx, f.workspaceID, f.client.ClientID, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Error("withdrawing a grant that does not exist succeeded")
	}
	if !f.introspect(t, accessToken) {
		t.Fatal("withdrawing nothing revoked a live token")
	}
	if err := f.provider.store.WithdrawConsent(ctx, f.workspaceID, f.client.ClientID, f.userID); err != nil {
		t.Fatalf("withdraw: %v", err)
	}
	if f.introspect(t, accessToken) {
		t.Error("the consent was withdrawn but its token still works")
	}
}
