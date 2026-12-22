/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"testing"
)

// runtimeRoles are the roles the platform's code runs as. None of them creates
// a temporary object, so none of them may (00211).
var runtimeRoles = []string{
	"gerege_nexus_api", "gerege_nexus_workspace", "gerege_nexus_public", "monitoring",
}

// PUBLIC holds neither TEMPORARY on the database nor CREATE on schema public,
// and no runtime role holds them by any other route — asked of the catalogue
// and then tried as each role, since a privilege inherited through a role
// membership would pass the first check and fail the second.
//
// pg_temp was the one place a runtime role could create anything: a temporary
// table, a trigger on it, a function in pg_temp. With arbitrary SQL that is a
// way to raise the trigger depth a depth-guarded BEFORE trigger reads.
func TestNoRuntimeRoleCreatesTemporaryObjects(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()

	var publicTemp, publicCreate bool
	if err := pool.QueryRow(ctx,
		`SELECT has_database_privilege('public', current_database(), 'TEMPORARY'),
		        has_schema_privilege('public', 'public', 'CREATE')`).Scan(&publicTemp, &publicCreate); err != nil {
		t.Fatalf("read PUBLIC's privileges: %v", err)
	}
	if publicTemp {
		t.Error("PUBLIC holds TEMPORARY on the database: every role can create temporary tables, triggers and functions")
	}
	if publicCreate {
		t.Error("PUBLIC holds CREATE on schema public")
	}

	for _, role := range runtimeRoles {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, role).Scan(&exists); err != nil {
			t.Fatalf("look for %s: %v", role, err)
		}
		if !exists {
			continue
		}
		var temp, create bool
		if err := pool.QueryRow(ctx,
			`SELECT has_database_privilege($1::name, current_database(), 'TEMPORARY'),
			        has_schema_privilege($1::name, 'public', 'CREATE')`, role).Scan(&temp, &create); err != nil {
			t.Fatalf("read %s's privileges: %v", role, err)
		}
		if temp {
			t.Errorf("%s holds TEMPORARY on the database", role)
		}
		// gerege_nexus_api creates each module's public.goose_db_version_<slug> at
		// start-up (appinstall/migrate.go), so 00211 leaves it CREATE on public.
		if create && role != "gerege_nexus_api" {
			t.Errorf("%s holds CREATE on schema public", role)
		}

		func() {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+role); err != nil {
				t.Fatalf("become %s: %v", role, err)
			}
			if !denied(t, tx, `CREATE TEMP TABLE zz_planted_temp (id int)`) {
				t.Errorf("%s created a temporary table", role)
			}
			if role != "gerege_nexus_api" && !denied(t, tx, `CREATE TABLE public.zz_planted_table (id int)`) {
				t.Errorf("%s created a table in schema public", role)
			}
		}()
	}
}
