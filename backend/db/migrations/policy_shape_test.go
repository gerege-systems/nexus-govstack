/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// Tables whose tenant_isolation policy is deliberately the narrow form, and
// why each one is.
//
// It sits outside the test because the first four entries are also the
// boundary between the two planes, and ownership_test.go checks its own list
// of them against this one. Two lists of the same four names drift.
var narrowPolicies = map[string]string{
	// Read-only views for the workspace's own quota screen.
	// One workspace's figures, shown to that workspace; widening them
	// would show them to a sibling workspace.
	"announcements":          "console, FOR SELECT",
	"feature_flag_overrides": "console, FOR SELECT",
	"workspace_quotas":       "console, FOR SELECT",
	"usage_events":           "console, FOR SELECT",

	// A phone's push token is held for the one workspace the session
	// registered it in (00144 moves it when its person switches). The device
	// line it was filed under was removed in 00152.

	// person_items was here, in the narrow form, while it was keyed by the
	// citizen's own workspace. Migration 00093 keyed it by the citizen instead
	// and moved it to registry, so it has no tenant_isolation policy to have a
	// shape: it isolates by app.current_user. The reasoning that put it here
	// survived the move — no sibling workspace has any business in one person's
	// list — and is now enforced by a policy that cannot express the wide form
	// at all, which is stronger than a narrow policy somebody could widen.

	// The audit trail. Every tenant-plane read of it names the active
	// workspace in its own WHERE (tenant_dashboard, the audit adapter, a
	// grant's history), so the wide form would show no screen anything more.
	// What it would add is 00037's `workspace_id IS NULL OR`, and on this table a
	// NULL workspace is a platform act — sign-in attempts, a person's own
	// workspace-less rows — which would then read to every workspace session.
	// Those rows have their own rule (00111's person_isolation). An
	// workspace's record of what it did is its own, whoever else the reader
	// works for. Writes are append-only by grant as well as by trigger (00101,
	// 00115, 00117), and the API's session-less path reads and appends through
	// platform_path.
	"audit_events": "audit trail, one workspace's own",
	// document_files was here — a signed file is not obviously something a
	// sibling workspace should read — and it went to
	// client-gerege-nexus with the documents app. Its policy is declared in
	// that repository's own migration, in the same narrow form and for the
	// same unreviewed reason.
}

// Two tenant-isolation policies with different shapes, written down.
//
// 00037 widened the read half of the rule: a session belonging to several
// workspaces reads across all of them, and still writes only into the active
// one. It did that by walking every table with a workspace_id, so on the day it ran
// there was one shape. Tables created since have been copied from whichever
// neighbour was open at the time, and about a quarter of them took the pre-00037
// form — including the nine Өртөө tables, until 00073.
//
// The narrow form errs closed, so nothing has leaked; what it does is hide
// rows from somebody entitled to see them, on some tables and not others,
// with nothing saying which. The remaining sixteen are listed above with a
// reason each, so the question "why is this one different" has an answer that
// is not "whoever wrote it copied the wrong file".
//
// A new table takes the wide form or is named here. Either is fine; being
// neither is how the split got this far.
func TestWorkspacePoliciesHaveTheShapeOnRecord(t *testing.T) {
	pool := testutil.DB(t)

	// Only the platform's own tables, which is why this test lives beside the
	// list of them. CI runs every package against one database, so a table
	// another package's test created is in pg_policies too — and its policy is
	// that test's business, not this one's.
	rows, err := pool.Query(context.Background(), `
		SELECT tablename, qual LIKE '%allowed_workspaces%'
		  FROM pg_policies
		 WHERE schemaname IN ('workspace', 'registry', 'platform') AND policyname = 'workspace_isolation'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	seen := map[string]bool{}
	for rows.Next() {
		var table string
		var wide bool
		if err := rows.Scan(&table, &wide); err != nil {
			t.Fatal(err)
		}
		if _, ours := platformTables[table]; !ours {
			continue
		}
		seen[table] = true
		reason, listed := narrowPolicies[table]
		switch {
		case wide && listed:
			t.Errorf("%s reads across workspaces but is listed as narrow (%q); remove the entry", table, reason)
		case !wide && !listed:
			t.Errorf(`%s uses the pre-00037 workspace_isolation policy:

    workspace_id = current_setting('app.current_workspace')

A session belonging to several workspaces will not see this table's rows for
any of them but the active one. That errs closed, so nothing leaks — it hides
rows from somebody entitled to see them, which is a bug that looks like an empty
screen.

Use the form 00037 and 00073 write, or add %q to the narrow list in this test
with the reason it is different.`, table, table)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	for table := range narrowPolicies {
		if !seen[table] {
			t.Errorf("the narrow list names %q, which has no workspace_isolation policy", table)
		}
	}
}
