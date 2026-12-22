/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The access mode, as the federated sign-in paths see it.
 *
 * The e-ID half of these is beside the mode itself in internal/domain/auth;
 * these three go through resolveOrProvisionSSOUser and the sign-in
 * configuration screen, and travel with sso_client_handlers.go.
 */

package identity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/accounts"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/jackc/pgx/v5/pgxpool"
)

func ssoModeServer(t *testing.T, mode string) (*Handlers, *settings.Store, *pgxpool.Pool) {
	t.Helper()
	pool := testutil.DB(t)

	store := settings.NewStore(pool)
	settings.UseStore(store)
	t.Cleanup(func() { settings.UseStore(nil) })

	setSSOMode(t, pool, store, mode)
	// Provisioning through SSO resolves a workspace and checks the quota, both of
	// which are the sign-in package's.
	authn := auth.New(auth.Deps{DB: pool})
	return New(Deps{DB: pool, Authn: authn, Accounts: accounts.New(pool, authn)}), store, pool
}

// setSSOMode writes the access mode and reloads, which is what the admin API's
// write does after it commits.
func setSSOMode(t *testing.T, pool *pgxpool.Pool, store *settings.Store, mode string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO registry.platform_settings (key, value) VALUES ($1, $2)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`,
		settings.AccessMode, mode); err != nil {
		t.Fatalf("write the access mode: %v", err)
	}
	if err := store.Load(context.Background()); err != nil {
		t.Fatalf("reload the settings: %v", err)
	}
}

func TestAPrivatePlatformProvisionsNobodyThroughSSO(t *testing.T) {
	server, _, pool := ssoModeServer(t, settings.AccessPrivate)

	slug := fmt.Sprintf("sso-jit-%d", time.Now().UnixNano())
	var workspaceID string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`, slug).
		Scan(&workspaceID); err != nil {
		t.Fatalf("create the provisioning workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
	})

	config := federation.Config{Issuer: "https://provider.example", WorkspaceSlug: slug}
	identity := &federation.Identity{
		Subject: fmt.Sprintf("subject-%d", time.Now().UnixNano()),
		Email:   fmt.Sprintf("stranger-%d@example.mn", time.Now().UnixNano()),
		Name:    "A Stranger",
	}

	if _, _, err := server.resolveOrProvisionSSOUser(context.Background(), config, identity); err == nil {
		t.Fatal("a private platform provisioned an account through a federated provider")
	}

	var people int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.members WHERE workspace_id = $1::uuid`, workspaceID).Scan(&people); err != nil {
		t.Fatalf("count the members: %v", err)
	}
	if people != 0 {
		t.Fatalf("%d accounts were created while the platform was private", people)
	}
}

// A team's invitation is the private platform's say-so: the verified address
// it names opens an account through a federated provider, and the invitation
// then waits for that account to answer it. An unverified claim to the same
// address does not.
func TestAPrivatePlatformProvisionsAnInvitedAddressThroughSSO(t *testing.T) {
	server, _, pool := ssoModeServer(t, settings.AccessPrivate)
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	email := fmt.Sprintf("invited-%d@example.mn", stamp)

	var workspaceID string
	if err := pool.QueryRow(ctx, `INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		fmt.Sprintf("sso-invite-%d", stamp)).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
	})
	if _, err := pool.Exec(ctx, `INSERT INTO workspace.member_invitations (workspace_id, email, expires_at)
		VALUES ($1, $2, now() + interval '1 day')`, workspaceID, email); err != nil {
		t.Fatal(err)
	}

	config := federation.Config{Issuer: "https://provider.example"}
	unverified := &federation.Identity{Subject: fmt.Sprintf("unverified-%d", stamp), Email: email, Name: "Somebody"}
	if _, _, err := server.resolveOrProvisionSSOUser(ctx, config, unverified); err == nil {
		t.Fatal("an unverified claim to an invited address opened an account")
	}
	invited := &federation.Identity{Subject: fmt.Sprintf("invited-%d", stamp), Email: strings.ToUpper(email), EmailVerified: true, Name: "Invited"}
	userID, _, err := server.resolveOrProvisionSSOUser(ctx, config, invited)
	if err != nil {
		t.Fatalf("the invited address was refused: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	offers, err := server.accounts.PendingInvitations(ctx, userID)
	if err != nil || len(offers) != 1 {
		t.Fatalf("the new account's invitations: %+v, %v", offers, err)
	}
}

// Switching to public takes effect on the next request, with no restart — the
// property that makes this a setting rather than an environment variable.
func TestSwitchingToPublicOpensProvisioningWithoutARestart(t *testing.T) {
	server, store, pool := ssoModeServer(t, settings.AccessPrivate)

	slug := fmt.Sprintf("open-%d", time.Now().UnixNano())
	var workspaceID string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`, slug).
		Scan(&workspaceID); err != nil {
		t.Fatalf("create the provisioning workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
	})

	config := federation.Config{Issuer: "https://provider.example", WorkspaceSlug: slug}
	identity := &federation.Identity{
		Subject: fmt.Sprintf("subject-%d", time.Now().UnixNano()),
		Email:   fmt.Sprintf("newcomer-%d@example.mn", time.Now().UnixNano()),
		Name:    "A Newcomer",
	}

	if _, _, err := server.resolveOrProvisionSSOUser(context.Background(), config, identity); err == nil {
		t.Fatal("the platform was open while private")
	}

	// The same process, the same objects, one row changed.
	setSSOMode(t, pool, store, settings.AccessPublic)

	userID, gotWorkspace, err := server.resolveOrProvisionSSOUser(context.Background(), config, identity)
	if err != nil {
		t.Fatalf("a public platform refused to provision: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})
	if gotWorkspace != workspaceID {
		t.Fatalf("the account landed in %s, want %s", gotWorkspace, workspaceID)
	}
}

// The sign-in screen has to know, or it offers a way in that this deployment
// will refuse.
func TestTheSignInConfigurationReportsTheMode(t *testing.T) {
	server, store, pool := ssoModeServer(t, settings.AccessPrivate)

	read := func() string {
		recorder := httptest.NewRecorder()
		server.HandleSSOConfig(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/auth/sso/config", nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("the configuration endpoint answered %d", recorder.Code)
		}
		var body struct {
			AccessMode string `json:"access_mode"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return body.AccessMode
	}

	if got := read(); got != settings.AccessPrivate {
		t.Fatalf("the configuration reports %q", got)
	}
	setSSOMode(t, pool, store, settings.AccessPublic)
	if got := read(); got != settings.AccessPublic {
		t.Fatalf("the configuration still reports %q after the switch", got)
	}
}
