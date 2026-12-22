/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package internal_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A database test binds the role production binds, or is listed here.
//
// TEST_DATABASE_URL signs in as the superuser, which is outside every
// row-level policy and every GRANT. A store test that runs its code on that
// connection proves the SQL and its WHERE clauses, and passes just the same when
// gerege_nexus_workspace or gerege_nexus_api is missing the grant or the policy the
// code needs — which in production is an empty screen with nothing in the log.
// testutil.AppPool / testutil.AsWorkspace are the platform's own pool for the code
// under test (fixtures may still be written as the superuser), and
// pkg/nexustest's As… calls are the same for a module's transaction.
//
// What this sees, file by file: a _test.go file that opens the test database
// itself (dbOpeners) and nowhere names a role binding (roleBinders). A file that
// reaches the database only through a helper defined in another file of its
// package is not seen; name its fixtures pool through testutil and it is.

// dbOpeners are how a test file reaches TEST_DATABASE_URL.
var dbOpeners = []string{
	"testutil.DB(",
	"testutil.DSN(",
	`os.Getenv("TEST_DATABASE_URL")`,
	"nexustest.Open(",
}

// roleBinders are the ways a test file puts its code under a role that is not
// the superuser.
var roleBinders = []string{
	"SET LOCAL ROLE",
	"SET ROLE",
	"SESSION AUTHORIZATION",
	"dbguard.Guard",
	"testutil.AppPool(",
	"testutil.AsWorkspace(",
	"nexustest.AsWorkspace(",
	"nexustest.AsUser(",
	"nexustest.AsPlatform(",
	"set_config('role'",
}

// unboundDBTests are the database test files, from the module root, that ran
// everything as the superuser when this list was written (2026-11-13). It is a
// ratchet: it may only shrink. A file that starts binding a role, moves or
// stops opening the database fails this test until its line is deleted; a new
// file that opens the database and binds nothing fails it too, and the answer is
// testutil.AppPool, not a new line here.
var unboundDBTests = []string{
	// The schema's own tests read the catalogue as its owner on purpose: what a
	// policy, a grant or an index *is* is not something a bound role may see.
	// The ones that assert what a role can do already SET LOCAL ROLE.
	"db/migrations/ai_at_home_test.go",
	"db/migrations/policy_shape_test.go",
	"db/migrations/schema_hygiene_test.go",
	"db/migrations/seed_roles_test.go",

	// The assembled server, the pool and the binding itself.
	"internal/platform/dbguard/rls_integration_test.go",
	"internal/platform/dbguard/sessionlock_db_test.go",
	"internal/server/app/capabilities_test.go",
	"internal/server/app/extra_modules_test.go",
	"internal/server/app/gate_e2e_test.go",
	"internal/server/hardening_test.go",
	"internal/server/modulejobs/modulejobs_test.go",
	"internal/server/route_policy_test.go",

	// The migration tool and the SDK, which connect as whatever they are given.
	"pkg/appsdk/appsdk_test.go",
	"pkg/migrate/lock_db_test.go",
	"pkg/migrate/migrate_test.go",
	"pkg/nexus/publicread_db_test.go",

	// Store and handler tests still to move onto testutil.AppPool.
	"internal/platform/credentials/credentials_db_test.go",
	"internal/domain/accounts/accessmode_test.go",
	"internal/domain/accounts/eid_password_db_test.go",
	"internal/domain/accounts/helpers_db_test.go",
	"internal/domain/apps/autoupdate_test.go",
	"internal/domain/apps/migrate_test.go",
	"internal/domain/apps/orphans_test.go",
	"internal/domain/apps/rootonly_db_test.go",
	"internal/domain/apps/catalog_history_test.go",
	"internal/domain/audit/audit_db_test.go",
	"internal/domain/auth/me_contract_db_test.go",
	"internal/domain/emailverify/integration_test.go",
	"internal/domain/identity/accessmode_test.go",
	"internal/domain/identity/binding_clock_db_test.go",
	"internal/domain/identity/eid/decoy_test.go",
	"internal/domain/identity/eid/pending_store_test.go",
	"internal/domain/identity/eidmongolia/state_db_test.go",
	"internal/domain/identity/google_link_e2e_test.go",
	"internal/domain/identity/social_test.go",
	"internal/domain/identity/unlink_test.go",
	"internal/domain/profile/workspace_test.go",
	"internal/domain/quota/users_db_test.go",
	"internal/domain/oauthserver/connector_db_test.go",
	"internal/domain/oauthserver/oauth2_flow_test.go",
}

// thisFile names every pattern above and is not a database test.
const thisFile = "internal/db_role_tests_test.go"

func TestDatabaseTestsBindTheRoleProductionBinds(t *testing.T) {
	root := ".." // the module root: this test runs in backend/internal
	var unbound []string
	opening := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err //nolint:wrapcheck // walk errors are reported as they are
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err //nolint:wrapcheck
		}
		rel = filepath.ToSlash(rel)
		if rel == thisFile {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err //nolint:wrapcheck
		}
		src := string(raw)
		if !containsAny(src, dbOpeners) {
			return nil
		}
		opening++
		if !containsAny(src, roleBinders) {
			unbound = append(unbound, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if opening == 0 {
		t.Fatal("no database test file was found; the walk is not looking where the tests are")
	}

	listed := make(map[string]bool, len(unboundDBTests))
	for _, file := range unboundDBTests {
		if listed[file] {
			t.Errorf("unboundDBTests lists %s twice", file)
		}
		listed[file] = true
	}
	found := make(map[string]bool, len(unbound))
	for _, file := range unbound {
		found[file] = true
		if !listed[file] {
			t.Errorf("%s opens the test database and runs everything as the superuser, which no policy "+
				"or GRANT applies to. Run the code under test on testutil.AppPool (testutil.AsWorkspace for a "+
				"request in a workspace); fixtures may stay on testutil.DB.", file)
		}
	}
	stale := []string{}
	for _, file := range unboundDBTests {
		if !found[file] {
			stale = append(stale, file)
		}
	}
	sort.Strings(stale)
	for _, file := range stale {
		t.Errorf("unboundDBTests lists %s, which binds a role now, or no longer opens the database "+
			"or exists: delete the line (the list only shrinks)", file)
	}
	t.Logf("%d database test files, %d of them still unbound", opening, len(unbound))
}

func containsAny(s string, patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}
