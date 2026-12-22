/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

// A person's own installs are FORCEd, not merely ENABLEd.
//
// 00112 wrote `person_isolation` and enabled row-level security, and stopped
// there. Postgres exempts a table's owner from its own policies unless the
// table is FORCEd, so every row of every person's App Store stayed readable —
// and writable — from the role the migrations run as. The application connects
// as gerege_nexus_workspace and was never exempt, which is exactly why nothing
// failed and nothing showed: the hole was on the owner's path, and the owner's
// path has no screen. 00102 put ENABLE and FORCE on consecutive lines for the
// three registry tables; 00128 supplies the line this table was missing.
//
// This half is asserted from the catalogue rather than by reading rows as the
// owner, because in CI the owner is the superuser the test database was created
// with, and a superuser bypasses row-level security whether or not it is
// forced. relforcerowsecurity is the fact the deployment's own owner role
// depends on; the behaviour half — that the policy still filters the role the
// application actually uses — is the second test below.
func TestAUsersInstallsAreForcedNotJustEnabled(t *testing.T) {
	pool := migrationsPool(t)

	var enabled, forced bool
	if err := pool.QueryRow(context.Background(), `
		SELECT cls.relrowsecurity, cls.relforcerowsecurity
		  FROM pg_class cls
		  JOIN pg_namespace n ON n.oid = cls.relnamespace AND n.nspname = 'workspace'
		 WHERE cls.relname = 'user_app_installations'`).Scan(&enabled, &forced); err != nil {
		t.Fatalf("read the catalogue: %v", err)
	}
	if !enabled {
		t.Error("user_app_installations: row-level security is off")
	}
	if !forced {
		t.Error("user_app_installations: row-level security is not forced — the owner reads every person's installs")
	}
}

// The policy still filters the role the application runs as.
//
// FORCE changes what the owner may do; it must change nothing for
// gerege_nexus_workspace, which is the role dbguard binds every request to. Two
// people, one row each, read back with app.current_user set to the first: one
// row, and not the other's. Written as the workspace role rather than as the
// login role, because a test that connects as the owner asserts nothing about
// a policy it is exempt from.
func TestAUserReadsOnlyTheirOwnInstallsAfterForce(t *testing.T) {
	pool := migrationsPool(t)
	ctx := context.Background()

	// One transaction, rolled back: this runs against the database every other
	// package's tests share.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	mine, theirs := uuid.New().String(), uuid.New().String()
	appID := fmt.Sprintf("zz.probe.installs.%d", time.Now().UnixNano())
	for _, owner := range []string{mine, theirs} {
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.user_app_installations (user_id, app_id, installed_version)
			 VALUES ($1::uuid, $2, '1.0.0')`, owner, appID); err != nil {
			t.Fatalf("set up: %v", err)
		}
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`SELECT set_config('app.current_workspace', '', true), set_config('app.allowed_workspaces', '', true),
		        set_config('app.current_user', $1, true)`, mine); err != nil {
		t.Fatalf("bind: %v", err)
	}

	var ownRows, otherRows int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM workspace.user_app_installations WHERE user_id = $1::uuid AND app_id = $2`,
		mine, appID).Scan(&ownRows); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM workspace.user_app_installations WHERE user_id = $1::uuid AND app_id = $2`,
		theirs, appID).Scan(&otherRows); err != nil {
		t.Fatal(err)
	}
	if ownRows != 1 {
		t.Error("a person cannot read their own install")
	}
	if otherRows != 0 {
		t.Error("a person reads somebody else's install")
	}
}
