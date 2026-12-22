/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The ceremony state, asked as the roles production asks it as (00209).
 *
 * From the superuser TEST_DATABASE_URL signs in as, a revoked grant and a held
 * one look the same, so these run on a pool that is what the platform's own
 * pool is: every connection's session user is gerege_nexus_api, and dbguard
 * binds each acquisition from its context — a request in a workspace runs
 * as gerege_nexus_workspace.
 */

package eidmongolia

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// asAPIPool is a pool whose sessions are gerege_nexus_api behind dbguard.
func asAPIPool(t *testing.T, owner *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	var apiRole bool
	if err := owner.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, dbguard.LoginRole).Scan(&apiRole); err != nil {
		t.Fatalf("look for the API role: %v", err)
	}
	if !apiRole {
		testutil.Skip(t, dbguard.LoginRole+" does not exist (run the migrations)")
	}
	cfg, err := pgxpool.ParseConfig(testutil.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SET SESSION AUTHORIZATION `+dbguard.LoginRole)
		return err
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	app, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := guard.Probe(probeCtx, app); err != nil {
		t.Fatal(err)
	}
	if !guard.Enabled() {
		testutil.Skip(t, "the test database carries no row-level security policies")
	}
	return app
}

// A ceremony started from a request in a workspace is stored and read back:
// the store steps onto the platform path, because the workspace role no longer
// reaches the table — which the direct read beside it shows.
func TestTheCeremonyStateIsKeptOnThePlatformPath(t *testing.T) {
	owner := statePool(t)
	app := asAPIPool(t, owner)
	request := nexus.WithWorkspaceID(context.Background(), uuid.NewString())

	var current string
	if err := app.QueryRow(request, `SELECT current_user::text`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != dbguard.WorkspaceRole {
		t.Fatalf("a request in a workspace runs as %s; want %s", current, dbguard.WorkspaceRole)
	}

	store := &stateStore{db: app}
	key := "eidmn-roles:" + uuid.NewString()
	forget(t, owner, key)
	if err := store.Set(request, key, "started", time.Minute); err != nil {
		t.Fatalf("a request could not store its ceremony: %v", err)
	}
	if err := store.Set(request, key, "approved", time.Minute); err != nil {
		t.Fatalf("a request could not move its ceremony on: %v", err)
	}
	if got, err := store.Get(request, key); err != nil || got != "approved" {
		t.Fatalf("a request read back %q, %v", got, err)
	}

	var n int
	err := app.QueryRow(request, `SELECT count(*) FROM registry.eid_sign_state`).Scan(&n)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("the workspace role read registry.eid_sign_state directly (%d rows, %v); want 42501", n, err)
	}
}
