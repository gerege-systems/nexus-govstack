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
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// What 00209 took from gerege_nexus_workspace, and what it left, asserted from the
// role. TEST_DATABASE_URL is a superuser, which no grant and no policy binds, so
// every check below either asks has_*_privilege about the workspace role or runs
// after SET LOCAL ROLE with the GUCs dbguard sets.

// rowQuerier is a pool or a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// holds reports whether role has privilege on the schema-qualified table, at
// table level (has_table_privilege; column grants do not count).
func holds(t *testing.T, q rowQuerier, role, table, privilege string) bool {
	t.Helper()
	var held bool
	if err := q.QueryRow(context.Background(),
		`SELECT has_table_privilege($1::name, $2::text, $3::text)`, role, table, privilege).Scan(&held); err != nil {
		t.Fatalf("read %s's %s on %s: %v", role, privilege, table, err)
	}
	return held
}

// The registry every workspace shares is read by requests and written only
// by the platform path (the installer, the catalogue sync, the ceremony store
// and the admin API). Four of the seven are not read by a request at all.
func TestTheWorkspaceRoleReadsButDoesNotWriteTheSharedRegistry(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, _ := twoWorkspaces(t, tx)
	asWorkspace(t, tx, a)

	// What a request reads: the role editor, the store and its history.
	for _, table := range []string{"permissions", "apps", "app_versions"} {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.`+table).Scan(&n); err != nil {
			t.Errorf("the workspace role can no longer read registry.%s: %v", table, err)
		}
	}
	// What no request reads: refused at the door.
	for _, table := range []string{"feature_flags", "eid_sign_state"} {
		if !denied(t, tx, `SELECT count(*) FROM registry.`+table) {
			t.Errorf("the workspace role reads registry.%s", table)
		}
	}
	for _, table := range []string{
		"permissions", "apps", "app_versions",
		"feature_flags", "eid_sign_state",
	} {
		for _, privilege := range []string{"INSERT", "UPDATE", "DELETE", "TRUNCATE"} {
			if !mayNot(t, tx, table, privilege) {
				t.Errorf("the workspace role holds %s on registry.%s; it is the platform path's to write", privilege, table)
			}
		}
	}
	if !denied(t, tx, `INSERT INTO registry.permissions (code, name) VALUES ('zz.planted.by.a.session', 'Planted')`) {
		t.Error("a session registered a permission every workspace shares")
	}
	if !denied(t, tx, `UPDATE registry.permissions SET root_only = NOT root_only WHERE false`) {
		t.Error("a session may decide which permissions are root's for every workspace")
	}

	// The writers keep what they write with: the login role (the platform path)
	// on all five.
	for _, table := range []string{
		"registry.permissions", "registry.apps", "registry.app_versions", "registry.feature_flags",
		"registry.eid_sign_state",
	} {
		for _, privilege := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
			if !holds(t, tx, apiRole, table, privilege) {
				t.Errorf("%s lost %s on %s; the platform path writes it", apiRole, privilege, table)
			}
		}
	}
}

// The platform path still writes the ceremony store, the permission registry
// and the catalogue — as the login role, which is what the code moved there
// runs as.
func TestThePlatformPathStillWritesTheSharedRegistry(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	onPlatformPath(t, tx)

	// In order: the version refers to the app. A failure aborts the
	// transaction, so the first one is the one that says what is wrong.
	for _, step := range []struct{ what, sql string }{
		{"store a ceremony", `INSERT INTO registry.eid_sign_state (key, value, expires_at)
		                      VALUES ('privilege-probe', 'x', NOW() + interval '1 minute')`},
		{"register a permission", `INSERT INTO registry.permissions (code, name) VALUES ('zz.privilege.probe', 'Probe')
		                           ON CONFLICT (code) DO UPDATE SET root_only = EXCLUDED.root_only`},
		{"sync an app", `INSERT INTO registry.apps (id, slug, name) VALUES ('zz.privilege.probe', 'zz-privilege-probe', 'Probe')
		                 ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name`},
		{"record its version", `INSERT INTO registry.app_versions (app_id, version, manifest)
		                        VALUES ('zz.privilege.probe', '1.0.0', '{}') ON CONFLICT (app_id, version) DO NOTHING`},
	} {
		if _, err := tx.Exec(ctx, step.sql); err != nil {
			t.Fatalf("the platform path could not %s: %v", step.what, err)
		}
	}
}

// A person's own row: the workspace role updates the six columns the profile
// screens write as text and nothing else; it inserts and deletes no one. The
// column list is what the code writes on that role (profile/workspace.go,
// username.go, email.go) — the password, the lockout and the Gerege number
// moved to the platform path in the same change.
func TestTheWorkspaceRoleUpdatesOnlyTheUsersOwnText(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	rows, err := pool.Query(ctx, `
		SELECT a.attname::text, has_column_privilege($1::name, a.attrelid, a.attnum, 'UPDATE')
		  FROM pg_attribute a
		 WHERE a.attrelid = 'registry.users'::regclass AND a.attnum > 0 AND NOT a.attisdropped`, workspaceRole)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := map[string]bool{"name": true, "phone": true, "locale": true, "timezone": true, "username": true, "email": true}
	var got []string
	for rows.Next() {
		var column string
		var held bool
		if err := rows.Scan(&column, &held); err != nil {
			t.Fatal(err)
		}
		if held {
			got = append(got, column)
		}
		if held != want[column] {
			t.Errorf("the workspace role's UPDATE on registry.users.%s is %v, want %v", column, held, want[column])
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("the workspace role updates no column of registry.users; the profile screens would answer 500")
	}
	for _, privilege := range []string{"INSERT", "UPDATE", "DELETE", "TRUNCATE"} {
		if holds(t, pool, workspaceRole, "registry.users", privilege) {
			t.Errorf("the workspace role holds table-level %s on registry.users", privilege)
		}
	}
	var insertsAColumn bool
	if err := pool.QueryRow(ctx, `SELECT has_any_column_privilege($1::name, 'registry.users'::regclass, 'INSERT')`,
		workspaceRole).Scan(&insertsAColumn); err != nil {
		t.Fatal(err)
	}
	if insertsAColumn {
		t.Error("the workspace role may insert a person; nothing on that role creates an account")
	}
	// The platform path keeps the whole row: the password change, sign-in,
	// the e-ID link and the sweeps write the rest.
	for _, privilege := range []string{"INSERT", "UPDATE", "DELETE"} {
		if !holds(t, pool, apiRole, "registry.users", privilege) {
			t.Errorf("%s lost %s on registry.users", apiRole, privilege)
		}
	}
}

// The grants 00190, 00194 and 00205 wrote, which 00169's default privileges on
// workspace had silently widened to all four, and the writes no workspace policy
// admits.
func TestTheWorkspaceRoleHoldsWhatItsMigrationsGranted(t *testing.T) {
	pool := schemaPool(t)
	for _, c := range []struct {
		table   string
		granted []string
	}{
		// Rebuilt by a job on the platform path; a request only reads it.
		// Invited and revoked (an UPDATE) by the workspace role; accepted on the
		// platform path; deleted only by cascade.
		{"workspace.member_invitations", []string{"SELECT", "INSERT", "UPDATE"}},
		// The boundary four: the platform writes them, a workspace reads its own.
		{"registry.announcements", []string{"SELECT"}},
		{"registry.feature_flag_overrides", []string{"SELECT"}},
		{"registry.workspace_quotas", []string{"SELECT"}},
		{"registry.usage_events", []string{"SELECT"}},
	} {
		for _, privilege := range []string{"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE"} {
			want := false
			for _, g := range c.granted {
				want = want || g == privilege
			}
			if held := holds(t, pool, workspaceRole, c.table, privilege); held != want {
				t.Errorf("%s: the workspace role's %s is %v, want %v", c.table, privilege, held, want)
			}
		}
	}
}

// A session asked to write what it no longer may, bound the way dbguard binds
// it, is refused rather than quietly matching nothing.
func TestTheWorkspaceRoleIsRefusedTheWritesNoPolicyAdmits(t *testing.T) {
	pool := registryPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	a, _ := twoWorkspaces(t, tx)
	asWorkspace(t, tx, a)
	for _, statement := range []string{
		`DELETE FROM workspace.member_invitations WHERE false`,
		`DELETE FROM registry.workspace_quotas WHERE false`,
		`DELETE FROM registry.usage_events WHERE false`,
		`DELETE FROM registry.announcements WHERE false`,
		`DELETE FROM registry.feature_flag_overrides WHERE false`,
	} {
		if !denied(t, tx, statement) {
			t.Errorf("the workspace role may run: %s", statement)
		}
	}
	// And what it still does, unchanged: reading its own figures.
	for _, table := range []string{"registry.workspace_quotas", "registry.usage_events"} {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Errorf("the workspace role can no longer read %s: %v", table, err)
		}
	}
}

// Every write the workspace role holds on a table under row-level security has a
// permissive policy that admits it for that role.
//
// Without one, the privilege does nothing a reviewer can see — an UPDATE or
// DELETE matches no row, an INSERT fails the policy — until somebody adds a
// policy for another reason and the old grant quietly starts working. 00209
// took six such grants away; this keeps a seventh from arriving. Column-level
// privileges count (has_any_column_privilege), which is how registry.users is
// granted.
func TestEveryWorkspaceWriteHasAPolicyThatAdmitsIt(t *testing.T) {
	pool := schemaPool(t)
	rows, err := pool.Query(context.Background(), `
		WITH workspace AS (SELECT oid FROM pg_roles WHERE rolname = $1::name)
		SELECT n.nspname, c.relname, w.privilege,
		       EXISTS (SELECT 1 FROM pg_policy p, workspace
		                WHERE p.polrelid = c.oid AND p.polpermissive
		                  AND (workspace.oid = ANY (p.polroles) OR 0::oid = ANY (p.polroles))
		                  AND p.polcmd IN ('*', w.cmd))
		  FROM pg_class c
		  JOIN pg_namespace n ON n.oid = c.relnamespace
		 CROSS JOIN (VALUES ('INSERT', 'a'::"char"), ('UPDATE', 'w'::"char"), ('DELETE', 'd'::"char")) AS w (privilege, cmd)
		 WHERE c.relkind IN ('r', 'p') AND c.relrowsecurity
		   AND n.nspname IN ('workspace', 'registry')
		   AND CASE w.privilege
		           WHEN 'DELETE' THEN has_table_privilege($1::name, c.oid, 'DELETE')
		           ELSE has_any_column_privilege($1::name, c.oid, w.privilege)
		       END`, workspaceRole)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	checked := 0
	var missing []string
	for rows.Next() {
		var schema, table, privilege string
		var admitted bool
		if err := rows.Scan(&schema, &table, &privilege, &admitted); err != nil {
			t.Fatal(err)
		}
		if _, ours := platformTables[table]; !ours {
			continue
		}
		checked++
		if !admitted {
			missing = append(missing, fmt.Sprintf("%s on %s.%s", privilege, schema, table))
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("the workspace role holds no write on any protected platform table; this test is asserting nothing")
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf(`the workspace role holds %s, and no policy for it admits that command.

Either the write is not the workspace role's — revoke it in the migration that
granted it (the platform path or a SECURITY DEFINER function writes instead) —
or it is, and the table needs the policy that says on whose rows.`, m)
	}
}

// No schema's default privileges hand the workspace role a new table.
//
// 00169 gave it SELECT, INSERT, UPDATE and DELETE on every table created later
// in public and in workspace, which turned "GRANT SELECT ON workspace.ai_memory"
// into all four and every module history into a table a request could rewrite.
// A migration grants the workspace role exactly what its code uses; nothing
// arrives by default (00209).
func TestNoDefaultPrivilegeGivesTheWorkspaceRoleATable(t *testing.T) {
	pool := schemaPool(t)
	rows, err := pool.Query(context.Background(), `
		SELECT r.rolname, coalesce(n.nspname, '(every schema)'), x.privilege_type
		  FROM pg_default_acl a
		  JOIN pg_roles r ON r.oid = a.defaclrole
		  LEFT JOIN pg_namespace n ON n.oid = a.defaclnamespace
		 CROSS JOIN LATERAL aclexplode(a.defaclacl) x
		 WHERE a.defaclobjtype = 'r'
		   AND x.grantee = (SELECT oid FROM pg_roles WHERE rolname = $1::name)`, workspaceRole)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var owner, schema, privilege string
		if err := rows.Scan(&owner, &schema, &privilege); err != nil {
			t.Fatal(err)
		}
		found = append(found, fmt.Sprintf("%s on tables %s creates in %s", privilege, owner, schema))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf(`default privileges give %s: %s.

Grant the workspace role what a new table's code uses in the migration that
creates it, and remove the default with ALTER DEFAULT PRIVILEGES ... REVOKE.`,
			workspaceRole, strings.Join(found, "; "))
	}
}

// The same rule as TestNewRegistryTableIsClosedToWorkspaceRole, for workspace: a
// table a migration (or a module's migration) creates there arrives shut.
func TestNewWorkspaceTableIsClosedToWorkspaceRole(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const table = "workspace.tenant_role_default_privilege_probe"
	if _, err := tx.Exec(ctx, `CREATE TABLE `+table+` (id integer)`); err != nil {
		t.Fatal(err)
	}
	for _, privilege := range []string{
		"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE", "REFERENCES", "TRIGGER",
	} {
		var allowed bool
		if err := tx.QueryRow(ctx, `SELECT has_table_privilege($1::name, $2, $3)`,
			workspaceRole, table, privilege).Scan(&allowed); err != nil {
			t.Fatal(err)
		}
		if allowed {
			t.Errorf("a newly created workspace table grants %s to %s", privilege, workspaceRole)
		}
	}
	// The platform path still gets its own, as 00169 meant.
	var platform bool
	if err := tx.QueryRow(ctx, `SELECT has_table_privilege($1::name, $2, 'INSERT')`, apiRole, table).Scan(&platform); err != nil {
		t.Fatal(err)
	}
	if !platform {
		t.Errorf("a newly created workspace table no longer grants INSERT to %s", apiRole)
	}
}
