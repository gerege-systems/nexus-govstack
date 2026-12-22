/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const assistantCallback = "https://claude.ai/api/mcp/auth_callback"

// registerAssistant registers a client the way an assistant does — through
// the endpoint, so the row is the one production writes: owned by the
// deployment's root workspace, created by nobody. Removed afterwards by its
// id, because nothing the test owns cascades to it.
func registerAssistant(t *testing.T, s *SSOProvider, pool *pgxpool.Pool) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.HandleRegister(rec, httptest.NewRequest(http.MethodPost, "/oauth2/register",
		strings.NewReader(`{"client_name":"Sweep probe","token_endpoint_auth_method":"none","redirect_uris":["`+assistantCallback+`"]}`)))
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != http.StatusCreated || out.ClientID == "" {
		t.Fatalf("registration answered %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM workspace.oauth2_clients WHERE client_id = $1`, out.ClientID)
	})
	return out.ClientID
}

// registeredAgo moves a client's registration into the past.
func registeredAgo(t *testing.T, pool *pgxpool.Pool, clientID string, ago time.Duration) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE workspace.oauth2_clients SET created_at = NOW() - $2::interval WHERE client_id = $1`,
		clientID, ago.String()); err != nil {
		t.Fatalf("age the registration: %v", err)
	}
}

// The janitor takes away an assistant's registration only when nothing says it
// was ever used: old enough, never exchanged a token, holding none, consented
// to by nobody. Everything else stays — a fresh registration, one in use, one
// a person approved, and every client that did not register itself.
//
// Run first as gerege_nexus_api, the role the janitor's connection has in
// production: under FORCE ROW LEVEL SECURITY a role that could not see the
// tokens or the consents would find every registration "unused", and the
// superuser this test connects as would never show it.
func TestTheJanitorRemovesOnlyRegistrationsNobodyUsed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	store := f.provider.store
	old := ConnectorUnusedRetention + 24*time.Hour

	abandoned := registerAssistant(t, f.provider, f.pool)
	registeredAgo(t, f.pool, abandoned, old)

	fresh := registerAssistant(t, f.provider, f.pool)

	used := registerAssistant(t, f.provider, f.pool)
	registeredAgo(t, f.pool, used, old)
	store.TouchClient(ctx, used)

	approved := registerAssistant(t, f.provider, f.pool)
	registeredAgo(t, f.pool, approved, old)
	if err := store.SaveConsent(ctx, f.workspaceID, f.userID, approved, connectorScopes); err != nil {
		t.Fatalf("consent: %v", err)
	}

	holding := registerAssistant(t, f.provider, f.pool)
	registeredAgo(t, f.pool, holding, old)
	if _, err := store.SaveToken(ctx, &Token{
		TokenHash: HashSecret("grt_" + NewIdentifier(48)), TokenType: tokenTypeRefresh,
		ClientID: holding, WorkspaceID: f.workspaceID, UserID: &f.userID, Scopes: connectorScopes,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("token: %v", err)
	}

	// Two clients that did not register themselves, as old and as unused: the
	// fixture's (registered by a person) and one no person is recorded for.
	registeredAgo(t, f.pool, f.client.ClientID, old)
	ownerless, err := store.CreateClient(ctx, &Client{
		WorkspaceID: f.workspaceID, ClientID: "app_sweep_" + NewIdentifier(8), ClientName: "Not an assistant",
		ClientType: clientTypePublic, RedirectURIs: []string{"https://client.test/callback"},
		GrantTypes: []string{"authorization_code"}, Scopes: []string{"openid"},
	}, "", "")
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	registeredAgo(t, f.pool, ownerless.ClientID, old)

	kept := []string{fresh, used, approved, holding, f.client.ClientID, ownerless.ClientID}
	all := append([]string{abandoned}, kept...)

	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_api`); err != nil {
		t.Fatalf("become the API's role: %v", err)
	}
	removed, err := deleteUnusedConnectors(ctx, tx, ConnectorUnusedRetention)
	if err != nil {
		t.Fatalf("sweep as the API's role: %v", err)
	}
	if removed < 1 {
		t.Errorf("the sweep removed %d registrations, want the abandoned one", removed)
	}
	rows, err := tx.Query(ctx, `SELECT client_id FROM workspace.oauth2_clients WHERE client_id = ANY($1)`, all)
	if err != nil {
		t.Fatal(err)
	}
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(left, abandoned) {
		t.Error("a registration nobody used in over the retention is still there")
	}
	for _, id := range kept {
		if !slices.Contains(left, id) {
			t.Errorf("the sweep removed %s, which is fresh, used, approved, holding a token or not an assistant's", id)
		}
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	// And through the store, on the pool, as the janitor calls it.
	if _, err := store.DeleteUnusedConnectors(ctx, ConnectorUnusedRetention); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if _, err := store.GetClient(ctx, abandoned); !errors.Is(err, ErrNotFound) {
		t.Errorf("the abandoned registration after the sweep: %v, want ErrNotFound", err)
	}
	for _, id := range kept {
		if _, err := store.GetClient(ctx, id); err != nil {
			t.Errorf("%s after the sweep: %v", id, err)
		}
	}
}

// The consent screen is told when the client in front of it registered itself,
// so it can say that nobody at this deployment vetted the name it carries.
// The field is always there: false is an answer.
func TestTheConsentPromptSaysWhenAClientRegisteredItself(t *testing.T) {
	f := newFixture(t)
	registeredItself := func(clientID, redirectURI string) bool {
		t.Helper()
		q := url.Values{
			"client_id":             {clientID},
			"redirect_uri":          {redirectURI},
			"scope":                 {"openid"},
			"state":                 {"state-123"},
			"code_challenge":        {f.challenge},
			"code_challenge_method": {"S256"},
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth2/consent?"+q.Encode(), nil)
		req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session"})
		rec := httptest.NewRecorder()
		f.provider.HandleConsentPrompt(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("the consent prompt for %s answered %d: %s", clientID, rec.Code, rec.Body.String())
		}
		var prompt map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &prompt); err != nil {
			t.Fatal(err)
		}
		flag, present := prompt["dynamically_registered"].(bool)
		if !present {
			t.Fatalf("the consent prompt for %s carries no dynamically_registered: %s", clientID, rec.Body.String())
		}
		return flag
	}

	if !registeredItself(registerAssistant(t, f.provider, f.pool), assistantCallback) {
		t.Error("an assistant that registered itself is not marked as such")
	}
	if registeredItself(f.client.ClientID, f.client.RedirectURIs[0]) {
		t.Error("a client somebody registered is marked as having registered itself")
	}
}
