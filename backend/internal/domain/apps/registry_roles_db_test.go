/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The installer's writes to the shared registry, asked as the roles production
 * asks them as (00209).
 *
 * registry.permissions, registry.apps and registry.app_versions are one row per
 * code or app for the whole deployment, and since 00209 the workspace role only
 * reads them. From the superuser TEST_DATABASE_URL signs in as, that change is
 * invisible, so the code under test runs on a pool that is what the platform's
 * own pool is: every connection's session user is gerege_nexus_api, and dbguard
 * binds each acquisition from its context.
 */

package apps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// apiRolePool is a pool whose sessions are gerege_nexus_api behind dbguard.
func apiRolePool(t *testing.T, owner *pgxpool.Pool) *pgxpool.Pool {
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

func isDenied(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42501"
}

// An installation started by a workspace's administrator registers the
// app's permissions on the platform path and hands them to that workspace's
// roles as the workspace role; the workspace role itself cannot write the registry.
func TestAnInstallRegistersPermissionsOffTheWorkspacesRole(t *testing.T) {
	owner := testutil.DB(t)
	app := apiRolePool(t, owner)
	ctx := context.Background()

	stamp := time.Now().UnixNano()
	read := fmt.Sprintf("zzreg%d.read", stamp)
	var workspaceID string
	if err := owner.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, 'Registry roles probe') RETURNING id::text`,
		fmt.Sprintf("zzreg-%d", stamp)).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = owner.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
		_, _ = owner.Exec(context.Background(), `DELETE FROM registry.permissions WHERE code = $1`, read)
	})
	request := nexus.WithWorkspaceID(ctx, workspaceID)

	probe := catalog.CatalogApp{ID: "mn.test.registryroles", Manifest: catalog.Manifest{
		ID: "mn.test.registryroles", Type: catalog.TypeExternal,
		Permissions: []nexus.PermissionDefinition{{Code: read, Name: "Read"}},
	}}

	// What installOrUpgrade does before its transaction.
	if err := registerAppPermissions(dbguard.OnPlatformPath(request), app, probe); err != nil {
		t.Fatalf("the platform path could not register the app's permissions: %v", err)
	}

	// And inside it, as the workspace role.
	tx, err := app.Begin(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var current, adminRoleID string
	if err := tx.QueryRow(request, `SELECT current_user::text`).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != dbguard.WorkspaceRole {
		t.Fatalf("the install transaction runs as %s; want %s", current, dbguard.WorkspaceRole)
	}
	if err := tx.QueryRow(request,
		`SELECT id::text FROM workspace.roles WHERE workspace_id = $1 AND code = 'admin'`, workspaceID).Scan(&adminRoleID); err != nil {
		t.Fatal(err)
	}
	if err := (&AppInstaller{}).grantAppPermissions(request, tx, workspaceID, adminRoleID, probe, nil); err != nil {
		t.Fatalf("the workspace role could not hand the permissions to its roles: %v", err)
	}
	if err := tx.Commit(request); err != nil {
		t.Fatal(err)
	}

	rows, err := owner.Query(ctx, `
		SELECT r.code FROM workspace.role_permissions rp
		  JOIN workspace.roles r ON r.id = rp.role_id
		  JOIN registry.permissions p ON p.id = rp.permission_id
		 WHERE r.workspace_id = $1::uuid AND p.code = $2 ORDER BY r.code`, workspaceID, read)
	if err != nil {
		t.Fatal(err)
	}
	holders, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(holders, []string{"admin", "manager", "user"}) {
		t.Errorf("the permission is held by %v, want admin, manager and user", holders)
	}

	// The registry itself is not the workspace role's to write.
	for _, statement := range []string{
		`INSERT INTO registry.permissions (code, name) VALUES ('zzreg.planted', 'Planted')`,
		`UPDATE registry.permissions SET root_only = NOT root_only WHERE false`,
		`DELETE FROM registry.permissions WHERE false`,
	} {
		if _, err := app.Exec(request, statement); !isDenied(err) {
			t.Errorf("the workspace role ran %s: want 42501, got %v", statement, err)
		}
	}
}

// "Check for updates" from a workspace's store writes the catalogue on the
// platform path; the workspace role reads it and cannot write it.
func TestACatalogueSyncFromARequestWritesOffTheWorkspacesRole(t *testing.T) {
	owner := testutil.DB(t)
	app := apiRolePool(t, owner)
	ctx := context.Background()

	stamp := time.Now().UnixNano()
	id := fmt.Sprintf("mn.test.syncroles%d", stamp)
	t.Cleanup(func() { _, _ = owner.Exec(context.Background(), `DELETE FROM registry.apps WHERE id = $1`, id) })
	installer := NewAppInstaller(app, []catalog.CatalogApp{{
		ID: id, Slug: fmt.Sprintf("syncroles-%d", stamp), Name: "Sync roles probe", Version: "1.0.0",
		Manifest: catalog.Manifest{ID: id, Type: catalog.TypeExternal},
	}}, "0.1.0")

	request := nexus.WithWorkspaceID(ctx, uuid.NewString())
	if err := installer.SyncCatalog(request); err != nil {
		t.Fatalf("a request's catalogue sync failed: %v", err)
	}
	var versions int
	if err := owner.QueryRow(ctx,
		`SELECT count(*) FROM registry.app_versions WHERE app_id = $1 AND version = '1.0.0'`, id).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 1 {
		t.Errorf("the sync recorded %d versions of the probe app, want 1", versions)
	}

	// What the store reads, the workspace role still reads.
	var seen int
	if err := app.QueryRow(request,
		`SELECT count(*) FROM registry.apps a JOIN registry.app_versions v ON v.app_id = a.id WHERE a.id = $1`, id).
		Scan(&seen); err != nil || seen != 1 {
		t.Fatalf("the workspace role cannot read the catalogue it was synced into: %d rows, %v", seen, err)
	}
	for _, statement := range []string{
		`UPDATE registry.apps SET name = name WHERE false`,
		`DELETE FROM registry.apps WHERE false`,
		`UPDATE registry.app_versions SET manifest = manifest WHERE false`,
		`DELETE FROM registry.app_versions WHERE false`,
	} {
		if _, err := app.Exec(request, statement); !isDenied(err) {
			t.Errorf("the workspace role ran %s: want 42501, got %v", statement, err)
		}
	}
}
