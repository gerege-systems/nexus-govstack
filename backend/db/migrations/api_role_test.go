/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"
)

// What 00115 did, asserted from the role it created.
//
// gerege_nexus_api is what DATABASE_URL points at once an operator switches off
// postgres. Every check that matters runs after SET LOCAL ROLE gerege_nexus_api:
// TEST_DATABASE_URL is a superuser, and from there a missing grant, a missing
// `platform_path` policy and a refused COPY TO PROGRAM all look like success.

const apiRole = "gerege_nexus_api"

// The role is a login and nothing else.
func TestTheAPIRoleIsNobodySpecial(t *testing.T) {
	pool := schemaPool(t)
	var login, super, bypass, createRole, createDB, replication, inherit bool
	if err := pool.QueryRow(context.Background(), `
		SELECT rolcanlogin, rolsuper, rolbypassrls, rolcreaterole, rolcreatedb, rolreplication, rolinherit
		  FROM pg_roles WHERE rolname = $1`, apiRole).
		Scan(&login, &super, &bypass, &createRole, &createDB, &replication, &inherit); err != nil {
		t.Fatalf("read %s: %v", apiRole, err)
	}
	if !login || super || bypass || createRole || createDB || replication || inherit {
		t.Errorf("%s: login=%v super=%v bypassrls=%v createrole=%v createdb=%v replication=%v inherit=%v; "+
			"want a login with none of the rest", apiRole, login, super, bypass, createRole, createDB, replication, inherit)
	}

	// dbguard SET ROLEs to this one, so the membership has to be there.
	for _, role := range []string{"gerege_nexus_workspace"} {
		var member bool
		if err := pool.QueryRow(context.Background(),
			`SELECT pg_has_role($1, $2, 'MEMBER')`, apiRole, role).Scan(&member); err != nil {
			t.Fatal(err)
		}
		if !member {
			t.Errorf("%s is not a member of %s; dbguard could not bind to it", apiRole, role)
		}
	}

	// And it owns nothing: an owner is outside its own table's policies unless
	// forced, and can drop them either way.
	var owned int
	if err := pool.QueryRow(context.Background(), `
		SELECT count(*) FROM pg_class c JOIN pg_roles r ON r.oid = c.relowner
		 WHERE r.rolname = $1`, apiRole).Scan(&owned); err != nil {
		t.Fatal(err)
	}
	if owned != 0 {
		t.Errorf("%s owns %d relations; it must own none", apiRole, owned)
	}
}

// Every protected table is reachable from the platform path.
//
// Without a `platform_path` policy a table with RLS enabled returns nothing to
// a role that is neither its owner nor BYPASSRLS — and the platform path is
// exactly signing in, resolving a session and the sweeps, so the failure is a
// login that silently stops working. A future migration that enables RLS and
// forgets the policy fails here.
func TestThePlatformPathReachesEveryProtectedTable(t *testing.T) {
	pool := schemaPool(t)
	rows, err := pool.Query(context.Background(), `
		SELECT c.relname,
		       EXISTS (SELECT 1 FROM pg_policy p
		                WHERE p.polrelid = c.oid AND p.polname = 'platform_path'
		                  AND (SELECT oid FROM pg_roles WHERE rolname = $1) = ANY (p.polroles)),
		       has_table_privilege($1, c.oid, 'SELECT')
		  FROM pg_class c
		  JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE c.relrowsecurity AND c.relkind IN ('r', 'p')
		   AND n.nspname IN ('registry', 'workspace', 'platform')`, apiRole)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var missing []string
	checked := 0
	for rows.Next() {
		var table string
		var policy, readable bool
		if err := rows.Scan(&table, &policy, &readable); err != nil {
			t.Fatal(err)
		}
		// Only the platform's own tables: CI runs every package against one
		// database, and another package's test tables are in pg_class too.
		if _, ours := platformTables[table]; !ours {
			continue
		}
		checked++
		if !policy || !readable {
			missing = append(missing, fmt.Sprintf("%s (platform_path=%v select=%v)", table, policy, readable))
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no protected platform table was found; this test is asserting nothing")
	}
	sort.Strings(missing)
	for _, table := range missing {
		t.Errorf(`%s is protected by row-level security and the API's login role cannot reach it.

Add to the migration that enabled RLS on it:

    CREATE POLICY platform_path ON <schema>.<table> TO gerege_nexus_api USING (true) WITH CHECK (true);

(and the grant, if the table was created by a role other than the one that ran 00115).`, table)
	}
}

// The platform path works as the new role, and what only postgres could do does not.
func TestTheAPIRoleSignsInButCannotEscape(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Made by the owner, read by the API: two workspaces (their roles are
	// seeded by trigger into workspace.roles, which tenant_isolation guards)
	// and one account to sign in to.
	a, b := twoWorkspaces(t, tx)
	email := fmt.Sprintf("api-role-%d@example.test", time.Now().UnixNano())
	if _, err := tx.Exec(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'API role')`, email); err != nil {
		t.Fatalf("set up the account: %v", err)
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE `+apiRole); err != nil {
		t.Fatalf("become %s: %v", apiRole, err)
	}

	// Signing in: the account lookup, with no session and no workspace bound.
	var id string
	if err := tx.QueryRow(ctx,
		`SELECT id::text FROM registry.users WHERE lower(email) = lower($1)`, email).Scan(&id); err != nil {
		t.Fatalf("the sign-in lookup failed as %s: %v", apiRole, err)
	}

	// The platform path crosses workspaces: platform_path, not
	// tenant_isolation, is what lets it see both.
	var seen int
	if err := tx.QueryRow(ctx,
		`SELECT count(DISTINCT workspace_id) FROM workspace.roles WHERE workspace_id IN ($1::uuid, $2::uuid)`,
		a, b).Scan(&seen); err != nil {
		t.Fatalf("read workspace.roles as %s: %v", apiRole, err)
	}
	if seen != 2 {
		t.Errorf("the platform path saw roles of %d workspaces, want 2 (platform_path policy missing?)", seen)
	}

	// The eID relying party's record, whose functions 00114 closed to PUBLIC.
	session := fmt.Sprintf("api-role-%d", time.Now().UnixNano())
	if _, err := tx.Exec(ctx,
		`SELECT registry.eid_rp_pending_put($1::varchar(64), '{"RPChallenge":"x"}'::jsonb, NOW() + interval '1 minute')`,
		session); err != nil {
		t.Fatalf("%s could not record an eID session: %v", apiRole, err)
	}

	// What a superuser or an owner could do and this role must not.
	for _, statement := range []string{
		`COPY (SELECT 1) TO PROGRAM 'true'`,
		`ALTER TABLE registry.users DISABLE ROW LEVEL SECURITY`,
		`DROP POLICY platform_path ON workspace.roles`,
		`CREATE ROLE api_role_escape_probe`,
		`CREATE TABLE workspace.api_role_escape_probe (id integer)`,
		`UPDATE workspace.audit_events SET action = action WHERE false`,
	} {
		if !denied(t, tx, statement) {
			t.Errorf("%s was allowed to run: %s", apiRole, statement)
		}
	}
}

// The migration history is not the API's to rewrite. 00115 granted DML on every
// table in public, which included goose's version tables: one injection that
// deleted from public.goose_db_version would have the next deploy re-run every
// migration. Reading stays allowed — readiness reports the version.
//
// The API role has no CREATE, so it cannot own a version table; any DML it holds
// on one is a grant, which 00115 and cmd/migrate revoke after every run.
//
// Every role the API runs as, not only the login role. The login role is
// NOINHERIT, so has_table_privilege on it says nothing about what a request can
// do after dbguard's SET ROLE — and until 00209 gerege_nexus_workspace, the role
// most requests run as, held DML on public.goose_db_version and, through
// 00169's default privileges on public, on every module history created later.
func TestNoRuntimeRoleCanRewriteMigrationHistory(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	for _, role := range []string{apiRole, workspaceRole, "gerege_nexus_public"} {
		t.Run(role, func(t *testing.T) {
			rows, err := pool.Query(ctx, `
				SELECT n.nspname, c.relname,
				       has_table_privilege($1::name, c.oid, 'INSERT'),
				       has_table_privilege($1::name, c.oid, 'UPDATE'),
				       has_table_privilege($1::name, c.oid, 'DELETE'),
				       has_table_privilege($1::name, c.oid, 'TRUNCATE')
				  FROM pg_class c
				  JOIN pg_namespace n ON n.oid = c.relnamespace
				 WHERE c.relkind = 'r' AND c.relname LIKE 'goose\_db\_version%'`, role)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			seen := 0
			for rows.Next() {
				var schema, table string
				var insert, update, del, truncate bool
				if err := rows.Scan(&schema, &table, &insert, &update, &del, &truncate); err != nil {
					t.Fatal(err)
				}
				seen++
				if insert || update || del || truncate {
					t.Errorf("%s may write %s.%s (insert=%v update=%v delete=%v truncate=%v); a rewritten version table re-runs migrations",
						role, schema, table, insert, update, del, truncate)
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if seen == 0 {
				t.Fatal("no goose_db_version table was found: this test is looking at the wrong database")
			}
		})
	}
}

// What a request can actually do to the history, asked as the role it runs as
// with a workspace bound: nothing. denied runs each statement in a
// savepoint and accepts only a privilege refusal.
func TestTheWorkspaceRoleCannotWriteTheMigrationHistory(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, _ := twoWorkspaces(t, tx)
	asWorkspace(t, tx, a)
	for _, statement := range []string{
		`INSERT INTO public.goose_db_version (version_id, is_applied) VALUES (99999, true)`,
		`UPDATE public.goose_db_version SET is_applied = is_applied WHERE false`,
		`DELETE FROM public.goose_db_version WHERE false`,
	} {
		if !denied(t, tx, statement) {
			t.Errorf("the workspace role may run: %s", statement)
		}
	}
}
