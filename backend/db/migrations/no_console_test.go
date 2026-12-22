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

// The baseline (00001): there is no console, so the console's role reaches nothing in this
// database. Where the role still exists (roles are the cluster's, and the
// baseline no longer creates it), its grants are what must be empty: a
// connection that could still SET ROLE to it must find nothing behind it.
func TestTheOperatorRoleReachesNothing(t *testing.T) {
	pool := migrationsPool(t)
	ctx := context.Background()
	// The baseline no longer creates the role; on a cluster that never had it
	// there is nothing to reach anything with.
	var exists bool
	if err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'gerege_nexus_operator')`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		return
	}
	for _, check := range []struct{ what, sql string }{
		{"a policy names it", `
			SELECT count(*) FROM pg_policy
			 WHERE 'gerege_nexus_operator'::regrole = ANY (polroles)`},
		{"it holds a table privilege", `
			SELECT count(*) FROM information_schema.role_table_grants
			 WHERE grantee = 'gerege_nexus_operator'`},
		{"it holds a column privilege", `
			SELECT count(*) FROM information_schema.column_privileges
			 WHERE grantee = 'gerege_nexus_operator'`},
		{"it may execute a function", `
			SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			 WHERE n.nspname IN ('public', 'registry', 'workspace', 'platform')
			   AND EXISTS (SELECT 1 FROM aclexplode(p.proacl) a
			                WHERE a.grantee = 'gerege_nexus_operator'::regrole)`},
		{"it may use a schema", `
			SELECT count(*) FROM pg_namespace n
			 WHERE EXISTS (SELECT 1 FROM aclexplode(n.nspacl) a
			                WHERE a.grantee = 'gerege_nexus_operator'::regrole)`},
		{"a default privilege grants it", `
			SELECT count(*) FROM pg_default_acl d
			 WHERE EXISTS (SELECT 1 FROM aclexplode(d.defaclacl) a
			                WHERE a.grantee = 'gerege_nexus_operator'::regrole)`},
	} {
		var n int
		if err := pool.QueryRow(ctx, check.sql).Scan(&n); err != nil {
			t.Fatalf("%s: %v", check.what, err)
		}
		if n != 0 {
			t.Errorf("%s: %d found; the console's role must reach nothing (00001)", check.what, n)
		}
	}
}

// The console's own tables and its warehouse are gone.
func TestTheConsoleTablesAreGone(t *testing.T) {
	pool := migrationsPool(t)
	var left []string
	err := pool.QueryRow(context.Background(), `
		SELECT coalesce(array_agg(n.nspname || '.' || c.relname), '{}')
		  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = 'dwh'
		    OR n.nspname = 'operator'
		    OR (n.nspname = 'platform' AND c.relname IN
		        ('operator_sessions', 'operator_audit', 'operator_accounts', 'console_apps', 'platform_backups'))`).Scan(&left)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("console tables still exist: %v", left)
	}
}
