/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A app tab's launch runs behind the session middleware, bound to the
// caller's workspace — where row-level security hides another workspace's
// client and the workspace role holds no grant on the signing keys. The launch
// reads both on the platform path, as the consent prompt does, so a person can
// open an app another workspace registered.
func TestALaunchFindsAnotherWorkspacesClientAndTheSigningKey(t *testing.T) {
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

	owner, caller := makeWorkspace(t, pool), makeWorkspace(t, pool)
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name)
		 VALUES ('launch-'||$1||'@example.com', 'x', 'Launch Tester') RETURNING id::text`,
		NewIdentifier(8)).Scan(&userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`, caller, userID); err != nil {
		t.Fatalf("membership: %v", err)
	}

	provider := &SSOProvider{store: NewStore(pool), issuer: testIssuer}
	client, err := provider.store.CreateClient(ctx, &Client{
		WorkspaceID: owner, ClientID: "app_launch_" + NewIdentifier(8), ClientName: "Another Workspace's App",
		ClientType: clientTypePublic, RedirectURIs: []string{"https://client.test/callback"},
		GrantTypes: []string{"authorization_code"}, Scopes: []string{"openid", "profile"},
	}, "", userID)
	if err != nil {
		t.Fatalf("create client: %v", err)
	}

	request := nexus.WithWorkspaceID(ctx, caller)
	claims := auth.UserClaims{UserID: userID, WorkspaceID: caller}
	request = auth.WithUserContext(request, claims)
	token, _, err := provider.MintLaunchToken(request, claims, client.ClientID, []string{"profile"}, true)
	if err != nil || token == "" {
		t.Fatalf("the launch of another workspace's app failed: %v", err)
	}
}
