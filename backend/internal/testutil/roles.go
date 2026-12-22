/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package testutil

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The roles a store test runs its code under.
//
// TEST_DATABASE_URL signs in as the superuser, and DB hands that connection
// out as it is: outside every row-level policy and every GRANT. A store test
// built on it proves the SQL and its WHERE clauses, and passes just the same
// when the role production runs as is missing a grant or a policy — the failure
// that reads, in production, as an empty screen with nothing in the log.
//
// AppPool is the platform's own pool instead. DB stays what fixtures are
// written with and read back through; the code under test runs on AppPool,
// with the context its production caller gives it:
//
//	owner := testutil.DB(t)                          // fixtures, as the superuser
//	ctx, pool := testutil.AsWorkspace(t, orgID, userID) // the code under test
//	s := &store{db: pool}
//	s.list(ctx, orgID)                               // as gerege_nexus_workspace, bound to orgID
//
// A fixture is seeded under the workspace the row really has in production: a
// test that seeds a row under the caller's own workspace to make a cross-tenant
// read pass proves nothing.
//
// internal/db_role_tests_test.go lists the database test files that never bind
// a role this way, and that list may only shrink.

// AppPool is a pool on TEST_DATABASE_URL shaped like the API's:
//
//   - every connection's session user is dbguard.LoginRole (gerege_nexus_api,
//     migration 00115), unprivileged, as DATABASE_URL is in production;
//   - dbguard binds each acquisition from its context, so a context with a
//     workspace runs as gerege_nexus_workspace with app.current_workspace,
//     app.allowed_workspaces and app.current_user set, a person-scoped one as the
//     workspace role with no workspace, and a context with neither — sign-in, a
//     sweep, nexus.WithoutWorkspace — as the login role under platform_path.
//
// It checks both bindings against the database before returning, and is
// closed when the test ends.
func AppPool(t testing.TB) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	dsn := DSN(t)

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("testutil: parse TEST_DATABASE_URL: %v", err)
	}
	// The session becomes the API's login role, so that dbguard's "role none"
	// is that role and not the superuser the connection authenticated as.
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SET SESSION AUTHORIZATION `+dbguard.LoginRole)
		return err
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)

	owner := DB(t)
	var apiRole bool
	if err := owner.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, dbguard.LoginRole).Scan(&apiRole); err != nil {
		t.Fatalf("testutil: look for %s: %v", dbguard.LoginRole, err)
	}
	if !apiRole {
		stop(t, dbguard.LoginRole+" does not exist (run the migrations)")
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("testutil: connect as %s: %v", dbguard.LoginRole, err)
	}
	t.Cleanup(pool.Close)
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := guard.Probe(probeCtx, pool); err != nil {
		t.Fatalf("testutil: probe the workspace binding: %v", err)
	}
	if !guard.Enabled() {
		stop(t, "the test database carries no row-level security policies")
	}

	// Said by the database rather than assumed: which role each path runs as.
	var current, session string
	var privileged bool
	if err := pool.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT current_user::text, session_user::text,
		        (SELECT r.rolsuper OR r.rolbypassrls FROM pg_roles r WHERE r.rolname = current_user)`).
		Scan(&current, &session, &privileged); err != nil {
		t.Fatalf("testutil: read the platform path's role: %v", err)
	}
	if current != dbguard.LoginRole || session != dbguard.LoginRole || privileged {
		t.Fatalf("testutil: the platform path runs as %s (session %s, privileged %v); want %s, unprivileged",
			current, session, privileged, dbguard.LoginRole)
	}
	probeWorkspace := "00000000-0000-0000-0000-000000000000"
	if err := pool.QueryRow(nexus.WithWorkspaceID(ctx, probeWorkspace),
		`SELECT current_user::text`).Scan(&current); err != nil {
		t.Fatalf("testutil: read the workspace path's role: %v", err)
	}
	if current != dbguard.WorkspaceRole {
		t.Fatalf("testutil: a request in a workspace runs as %s; want %s", current, dbguard.WorkspaceRole)
	}
	return pool
}

// WorkspaceContext is what the session middleware hands a handler for userID
// acting in workspaceID: the claims and the acting workspace, and — when the
// session reads across several workspaces — the read set (allowed; empty
// means workspaceID alone, which is every session until somebody asks for more).
// userID may be empty for a caller without a person (a module job).
func WorkspaceContext(workspaceID, userID string, allowed ...string) context.Context {
	ctx := context.Background()
	if userID != "" {
		ctx = nexus.WithUser(ctx, nexus.UserClaims{UserID: userID, WorkspaceID: workspaceID, AllowedWorkspaceIDs: allowed})
	}
	ctx = nexus.WithWorkspaceID(ctx, workspaceID)
	return nexus.WithAllowedWorkspaces(ctx, allowed)
}

// AsWorkspace is WorkspaceContext on a fresh AppPool: the code under test, given
// both, reads and writes exactly as userID's request in workspaceID would. A test
// that acts for several workspaces builds one AppPool and several
// TenantContexts instead.
func AsWorkspace(t testing.TB, workspaceID, userID string, allowed ...string) (context.Context, *pgxpool.Pool) {
	t.Helper()
	return WorkspaceContext(workspaceID, userID, allowed...), AppPool(t)
}
