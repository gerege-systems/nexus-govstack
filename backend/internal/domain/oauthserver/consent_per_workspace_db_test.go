/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A consent row belongs to the workspace the person acted in when they gave
// it, and row-level security shows only that workspace's rows. It was
// unique per (user, client), so the same person consenting to the same client
// from a second workspace collided with a row it could not see, and the
// consent could never be recorded. 00145 makes it unique per (workspace, user,
// client): one grant per workspace, which is what the policy already said.
func TestAUserConsentsToOneClientFromTwoWorkspaces(t *testing.T) {
	dsn := testutil.DSN(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := guard.Probe(probeCtx, pool); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !guard.Enabled() {
		testutil.Skip(t, "the test database carries no row-level security policies")
	}

	first, second := makeWorkspace(t, pool), makeWorkspace(t, pool)
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name)
		 VALUES ('consent2-'||$1||'@example.com', 'x', 'Consent Tester') RETURNING id::text`,
		NewIdentifier(8)).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	store := NewStore(pool)
	client, err := store.CreateClient(ctx, &Client{
		WorkspaceID: first, ClientID: "app_twice_" + NewIdentifier(8), ClientName: "Twice",
		ClientType: clientTypeConfidential, RedirectURIs: []string{"https://client.test/cb"},
		GrantTypes: SupportedGrantTypes, Scopes: []string{"openid", "email"},
	}, HashSecret("sec_"+NewIdentifier(48)), userID)
	if err != nil {
		t.Fatalf("create client: %v", err)
	}

	in := func(workspaceID string) context.Context {
		return auth.WithUserContext(nexus.WithWorkspaceID(ctx, workspaceID),
			auth.UserClaims{UserID: userID, WorkspaceID: workspaceID})
	}
	if err := store.SaveConsent(in(first), first, userID, client.ClientID, []string{"openid", "email"}); err != nil {
		t.Fatalf("consent in the first workspace: %v", err)
	}
	if err := store.SaveConsent(in(second), second, userID, client.ClientID, []string{"openid"}); err != nil {
		t.Fatalf("consent in the second workspace: %v", err)
	}
	// Each workspace reads its own grant, not the other's.
	got, err := store.GetConsent(in(second), second, userID, client.ClientID)
	if err != nil || !slices.Equal(got, []string{"openid"}) {
		t.Errorf("the second workspace reads %v, %v", got, err)
	}
	got, err = store.GetConsent(ctx, first, userID, client.ClientID)
	if err != nil || !slices.Equal(got, []string{"openid", "email"}) {
		t.Errorf("the first workspace's grant reads %v, %v", got, err)
	}
}
