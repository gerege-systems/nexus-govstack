/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A client belongs to the workspace that registered it and signs in the
// users of every other one — that is what federating a separate deployment
// means, and issueAuthCode says so where it stores the user's workspace rather
// than the client's. The consent endpoints sit behind the session middleware,
// where dbguard binds the connection to the caller's workspace and row-level
// security hides every client but that workspace's own. Reading the client on the
// workspace path there answered "unknown or disabled client" to every first
// consent across a workspace boundary, and no such sign-in ever completed.
//
// This needs the guarded pool to reproduce, so it builds its own rather than
// using newFixture's.
func TestConsentPromptFindsAnotherWorkspacesClient(t *testing.T) {
	dsn := testutil.DSN(t)
	ctx := context.Background()

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	// t.Cleanup rather than defer, and registered before anything that has a
	// row to remove: deferred calls run when the test function returns, which
	// is *before* its cleanups, so a deferred Close leaves every cleanup below
	// talking to a closed pool. They discard their errors, so the failure is
	// silent and the rows stay — this test was leaving two workspaces and an
	// account behind in every database it had ever been run against.
	t.Cleanup(pool.Close)
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := guard.Probe(probeCtx, pool); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !guard.Enabled() {
		testutil.Skip(t, "the test database carries no row-level security policies")
	}

	owner := makeWorkspace(t, pool)  // registers the client
	caller := makeWorkspace(t, pool) // signs in to it

	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name)
		 VALUES ('consent-'||$1||'@example.com', 'x', 'Consent Tester') RETURNING id::text`,
		NewIdentifier(8)).Scan(&userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	// `::uuid`, because userID is a string and `uuid = text` has no operator.
	// Without the cast the cleanup fails, the error is discarded, and every run
	// of this test leaves an account behind in whatever database it ran against.
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})

	provider := &SSOProvider{store: NewStore(pool), issuer: testIssuer}
	provider.AttachSessions(&fakeSessions{claims: auth.UserClaims{
		UserID: userID, WorkspaceID: caller, Email: "consent@example.com",
	}})

	client, err := provider.store.CreateClient(ctx, &Client{
		WorkspaceID:  owner,
		ClientID:     "app_cross_" + NewIdentifier(8),
		ClientName:   "Another Tenant's App",
		ClientType:   clientTypeConfidential,
		RedirectURIs: []string{"https://client.test/callback"},
		GrantTypes:   SupportedGrantTypes,
		Scopes:       []string{"openid", "profile", "email"},
	}, HashSecret("sec_"+NewIdentifier(48)), userID)
	if err != nil {
		t.Fatalf("create client: %v", err)
	}

	q := url.Values{
		"client_id":             {client.ClientID},
		"redirect_uri":          {client.RedirectURIs[0]},
		"scope":                 {"openid profile email"},
		"state":                 {"state-123"},
		"code_challenge":        {"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"},
		"code_challenge_method": {"S256"},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth2/consent?"+q.Encode(), nil)
	// What the session middleware puts there, and what dbguard binds the
	// connection to.
	req = req.WithContext(nexus.WithWorkspaceID(req.Context(), caller))
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session"})
	rec := httptest.NewRecorder()
	provider.HandleConsentPrompt(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the consent screen could not describe another workspace's client: %d — %s",
			rec.Code, rec.Body.String())
	}
}

func makeWorkspace(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name)
		 VALUES ('consent-'||substr(gen_random_uuid()::text, 1, 8), 'Consent test') RETURNING id::text`).
		Scan(&id); err != nil {
		t.Fatalf("workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, id)
	})
	return id
}
