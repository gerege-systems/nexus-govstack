/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// What 00125 did: every SECURITY DEFINER function names pg_catalog first and
// pg_temp last in its search_path.
//
// A definer function runs as its owner, and its search_path decides what an
// unqualified name in its body means. pg_temp that is not listed is searched
// FIRST for relations, so a caller's temporary table can stand in for a
// platform table under the owner's privileges. pg_catalog listed first keeps
// the built-in operators and functions from being shadowed.

// searchPathOf returns the schemas in a proconfig search_path entry, in order.
func searchPathOf(config []string) []string {
	for _, entry := range config {
		value, ok := strings.CutPrefix(entry, "search_path=")
		if !ok {
			continue
		}
		var schemas []string
		for _, schema := range strings.Split(value, ",") {
			schemas = append(schemas, strings.Trim(strings.TrimSpace(schema), `"`))
		}
		return schemas
	}
	return nil
}

func pathIsSafe(schemas []string) bool {
	return len(schemas) >= 2 && schemas[0] == "pg_catalog" && schemas[len(schemas)-1] == "pg_temp"
}

// The schema as it is, which is the only authority: a function can be changed
// by a later ALTER FUNCTION that a text search would miss.
func TestEveryDefinerFunctionSearchesPgCatalogFirstAndPgTempLast(t *testing.T) {
	pool := schemaPool(t)
	rows, err := pool.Query(context.Background(), `
		SELECT p.oid::regprocedure::text, coalesce(p.proconfig, '{}')
		  FROM pg_proc p
		  JOIN pg_namespace n ON n.oid = p.pronamespace
		 WHERE p.prosecdef
		   AND n.nspname IN ('public', 'registry', 'workspace', 'platform')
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
		var config []string
		if err := rows.Scan(&name, &config); err != nil {
			t.Fatal(err)
		}
		checked++
		if schemas := searchPathOf(config); !pathIsSafe(schemas) {
			t.Errorf(`%s is SECURITY DEFINER with search_path %q.

Give it pg_catalog first and pg_temp last, and schema-qualify the names in its body:

    ALTER FUNCTION <schema>.<function>(<args>) SET search_path = pg_catalog, <schemas>, pg_temp;`,
				name, strings.Join(schemas, ", "))
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no SECURITY DEFINER function was found; this test is asserting nothing")
	}
}

// The same rule at review time, without a database, for the migrations written
// after it: a new definer function carries its safe path in the statement that
// creates it. The Up section only — a Down restores what was there before.
var (
	definerClause  = regexp.MustCompile(`(?is)SECURITY\s+DEFINER(.*?)\bAS\s+\$`)
	searchPathList = regexp.MustCompile(`(?i)search_path\s*=\s*([a-z_",\t ]+)`)
)

// The 00169 baseline is pg_dump's text (`SET search_path TO 'pg_catalog', …`) of
// functions the database test above already checks; the rule reads what is
// written by hand after it.
const firstMigrationWithTheRule = 170

func TestNewDefinerFunctionsDeclareASafeSearchPath(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		match := migrationName.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		if number, _ := strconv.Atoi(match[1]); number < firstMigrationWithTheRule {
			continue
		}
		body, err := os.ReadFile(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(body), "-- +goose Down")
		// Headers here talk about SECURITY DEFINER in prose; only statements count.
		up = sqlComment.ReplaceAllString(up, "")
		for _, clause := range definerClause.FindAllStringSubmatch(up, -1) {
			list := searchPathList.FindStringSubmatch(clause[1])
			var schemas []string
			if list != nil {
				// "pg_catalog, registry, pg_temp AS" — the list ends where a
				// word follows a schema without a comma.
				for _, schema := range strings.Split(list[1], ",") {
					fields := strings.Fields(strings.Trim(strings.TrimSpace(schema), `"`))
					if len(fields) > 0 {
						schemas = append(schemas, fields[0])
					}
				}
			}
			if !pathIsSafe(schemas) {
				t.Errorf("%s declares a SECURITY DEFINER function with search_path %q; want pg_catalog first and pg_temp last",
					entry.Name(), strings.Join(schemas, ", "))
			}
		}
	}
}
