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

// No SECURITY DEFINER function is executable by PUBLIC, which every role is a
// member of — the operator role and module code included. 00104 re-created
// request_to_join with DROP + CREATE, the new function came back with
// PostgreSQL's default EXECUTE to PUBLIC, and nothing noticed until 00124.
//
// Trigger functions are left out: they cannot be called, only fired, and
// PostgreSQL checks no EXECUTE for that.
func TestNoDefinerFunctionIsExecutableByPublic(t *testing.T) {
	pool := schemaPool(t)
	rows, err := pool.Query(context.Background(), `
		SELECT p.oid::regprocedure::text,
		       EXISTS (SELECT 1 FROM aclexplode(coalesce(p.proacl, acldefault('f', p.proowner))) a
		                WHERE a.grantee = 0 AND a.privilege_type = 'EXECUTE')
		  FROM pg_proc p
		  JOIN pg_namespace n ON n.oid = p.pronamespace
		 WHERE p.prosecdef
		   AND n.nspname NOT IN ('pg_catalog', 'information_schema')
		   AND n.nspname NOT LIKE 'pg\_%'
		   AND p.prorettype NOT IN ('trigger'::regtype, 'event_trigger'::regtype)
		   AND NOT EXISTS (SELECT 1 FROM pg_depend d
		                    WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid
		                      AND d.deptype = 'e')
		 ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	checked := 0
	for rows.Next() {
		var name string
		var public bool
		if err := rows.Scan(&name, &public); err != nil {
			t.Fatal(err)
		}
		checked++
		if public {
			t.Errorf(`%s is SECURITY DEFINER and PUBLIC may EXECUTE it.

A function created (or dropped and created again) gets EXECUTE for PUBLIC by
default. Revoke it in the same migration and grant the roles that call it:

    REVOKE ALL ON FUNCTION <schema>.<function>(<args>) FROM PUBLIC;
    GRANT EXECUTE ON FUNCTION <schema>.<function>(<args>) TO <role>;`, name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no SECURITY DEFINER function was found; this test is asserting nothing")
	}
}
