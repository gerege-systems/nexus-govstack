/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// A person is isolated by being that person.
//
// registry.users and the two identity tables carry no workspace_id, so 00029 never
// reached them: until 00102 the workspace role could read every account on the
// deployment, every e-mail address, and every eID or SSO link. The application
// filter was the only thing between a forgotten WHERE and that list.
//
// The policy is `person_isolation`. The rule is "me, or somebody I work with",
// and the second half is inherited
// rather than restated: the EXISTS reads workspace.memberships, which is itself
// under row-level security, so it can only see the memberships of the
// workspaces the caller is acting in.

func userPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	return pool
}

func TestOneWorkspacesPeopleAreInvisibleToAnother(t *testing.T) {
	pool := userPool(t)
	ctx := context.Background()

	// One transaction, rolled back: this runs against the database every other
	// package's tests share.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	var workspaceA, workspaceB, userA, userB string
	for _, step := range []struct {
		sql  string
		args []any
		into *string
	}{
		{`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
			[]any{fmt.Sprintf("person-a-%d", stamp)}, &workspaceA},
		{`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
			[]any{fmt.Sprintf("person-b-%d", stamp)}, &workspaceB},
		{`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'A') RETURNING id::text`,
			[]any{fmt.Sprintf("person-a-%d@isolation.test", stamp)}, &userA},
		{`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'B') RETURNING id::text`,
			[]any{fmt.Sprintf("person-b-%d@isolation.test", stamp)}, &userB},
	} {
		if err := tx.QueryRow(ctx, step.sql, step.args...).Scan(step.into); err != nil {
			t.Fatalf("set up: %v", err)
		}
	}
	for _, member := range []struct{ workspace, user string }{{workspaceA, userA}, {workspaceB, userB}} {
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`,
			member.workspace, member.user); err != nil {
			t.Fatalf("make a membership: %v", err)
		}
	}
	// A second person in A, so "somebody I work with" is a real answer rather
	// than a synonym for "me".
	var colleague string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Colleague') RETURNING id::text`,
		fmt.Sprintf("colleague-%d@isolation.test", stamp)).Scan(&colleague); err != nil {
		t.Fatalf("set up: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`,
		workspaceA, colleague); err != nil {
		t.Fatalf("make a membership: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO registry.user_sso_identities (user_id, issuer, subject, email)
		 VALUES ($1::uuid, 'https://issuer.test', $2, $3)`,
		userB, fmt.Sprintf("subject-%d", stamp), fmt.Sprintf("person-b-%d@isolation.test", stamp)); err != nil {
		t.Fatalf("link an identity: %v", err)
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	bind := func(t *testing.T, workspace, user string) {
		t.Helper()
		if _, err := tx.Exec(ctx,
			`SELECT set_config('app.current_workspace', $1, true), set_config('app.allowed_workspaces', $2, true),
			        set_config('app.current_user', $3, true)`,
			workspace, "{"+workspace+"}", user); err != nil {
			t.Fatalf("bind: %v", err)
		}
	}
	visible := func(t *testing.T, id string) bool {
		t.Helper()
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.users WHERE id = $1::uuid`, id).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n == 1
	}

	bind(t, workspaceA, userA)
	if !visible(t, userA) {
		t.Error("a person cannot see their own account")
	}
	if !visible(t, colleague) {
		t.Error("a person cannot see somebody they work with")
	}
	if visible(t, userB) {
		t.Error("a person can see an account in another workspace")
	}

	var identities int
	if err := tx.QueryRow(ctx,
		`SELECT count(*) FROM registry.user_sso_identities WHERE user_id = $1::uuid`, userB).Scan(&identities); err != nil {
		t.Fatalf("count identities: %v", err)
	}
	if identities != 0 {
		t.Error("another workspace's sign-in identity is readable")
	}

	// And the other way round, so the rule is the caller's own binding rather
	// than something about the rows.
	bind(t, workspaceB, userB)
	if !visible(t, userB) {
		t.Error("a person cannot see their own account from their own workspace")
	}
	if visible(t, userA) || visible(t, colleague) {
		t.Error("the other workspace's people are readable")
	}

	// Writing across the boundary is refused by the same expression.
	if _, err := tx.Exec(ctx,
		`UPDATE registry.users SET name = 'renamed by a stranger' WHERE id = $1::uuid`, userA); err == nil {
		var renamed int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM registry.users WHERE name = 'renamed by a stranger'`).Scan(&renamed); err == nil && renamed > 0 {
			t.Error("a stranger renamed somebody in another workspace")
		}
	}
}

// A person standing in no workspace — dbguard's person path — sees
// themselves and nobody else. The binding is the strictest one the guard makes,
// and this is the table where "nobody else" has to include every account on the
// deployment.
func TestSomebodyInNoWorkspaceSeesOnlyThemselves(t *testing.T) {
	pool := userPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	var alone, other string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Alone') RETURNING id::text`,
		fmt.Sprintf("alone-%d@isolation.test", stamp)).Scan(&alone); err != nil {
		t.Fatalf("set up: %v", err)
	}
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Other') RETURNING id::text`,
		fmt.Sprintf("other-%d@isolation.test", stamp)).Scan(&other); err != nil {
		t.Fatalf("set up: %v", err)
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	// The person path: a user, no workspace, no allowed list.
	if _, err := tx.Exec(ctx,
		`SELECT set_config('app.current_workspace', '', true), set_config('app.allowed_workspaces', '', true),
		        set_config('app.current_user', $1, true)`, alone); err != nil {
		t.Fatalf("bind: %v", err)
	}

	var mine, theirs int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.users WHERE id = $1::uuid`, alone).Scan(&mine); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM registry.users WHERE id = $1::uuid`, other).Scan(&theirs); err != nil {
		t.Fatal(err)
	}
	if mine != 1 {
		t.Error("somebody in no workspace cannot see their own account")
	}
	if theirs != 0 {
		t.Error("somebody in no workspace can see another account")
	}
}

// 00131: a colleague reads a person, and does not rewrite them.
//
// Until 00131 `person_isolation` had no FOR clause, so "me, or somebody I work
// with" was the rule for every command: anybody in a workspace could, on
// the workspace role, set a colleague's password_hash or e-mail, or repoint their
// eID link at a different person_etsi — one handler bug away from taking over
// that colleague's eID sign-in. Reading stays wide (`person_isolation`, now FOR
// SELECT); writing is `user_inserts_self`, `user_updates_self` and
// `user_deletes_self`, which admit the caller's own rows and nothing else.
//
// A refused UPDATE or DELETE under row-level security is not an error: the
// rows are simply not there to be written, so the assertion is on the row
// count and on the row afterwards. A refused INSERT is an error (42501), and
// runs in a savepoint so the transaction survives it.
func TestAColleagueReadsButDoesNotRewriteAUser(t *testing.T) {
	pool := userPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	var workspace, user, colleague string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		fmt.Sprintf("colleague-%d", stamp)).Scan(&workspace); err != nil {
		t.Fatalf("set up: %v", err)
	}
	for who, into := range map[string]*string{"user": &user, "colleague": &colleague} {
		if err := tx.QueryRow(ctx,
			`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'original', $2) RETURNING id::text`,
			fmt.Sprintf("%s-%d@rewrite.test", who, stamp), who).Scan(into); err != nil {
			t.Fatalf("set up: %v", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`,
			workspace, *into); err != nil {
			t.Fatalf("make a membership: %v", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO registry.user_eid_identities (user_id, civil_id, user_etsi)
			 VALUES ($1::uuid, $2, $3)`,
			*into, fmt.Sprintf("c-%s-%d", who[:1], stamp), fmt.Sprintf("etsi-%s-%d", who, stamp)); err != nil {
			t.Fatalf("link an eID identity: %v", err)
		}
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	if _, err := tx.Exec(ctx,
		`SELECT set_config('app.current_workspace', $1, true), set_config('app.allowed_workspaces', $2, true),
		        set_config('app.current_user', $3, true)`,
		workspace, "{"+workspace+"}", user); err != nil {
		t.Fatalf("bind: %v", err)
	}

	// Reading a colleague is unchanged: the rights screen and the audit names.
	for table, query := range map[string]string{
		"users":               `SELECT count(*) FROM registry.users WHERE id = $1::uuid`,
		"user_eid_identities": `SELECT count(*) FROM registry.user_eid_identities WHERE user_id = $1::uuid`,
	} {
		var n int
		if err := tx.QueryRow(ctx, query, colleague).Scan(&n); err != nil {
			t.Fatalf("read a colleague's %s: %v", table, err)
		}
		if n != 1 {
			t.Errorf("a colleague's %s row is not readable (%d rows); user_isolation stopped reading", table, n)
		}
	}

	// Writing a colleague is not: every statement finds nothing to write.
	for what, statement := range map[string]string{
		"set a colleague's password":  `UPDATE registry.users SET password_hash = 'chosen by a colleague' WHERE id = $1::uuid`,
		"change a colleague's e-mail": `UPDATE registry.users SET email = 'taken@rewrite.test' WHERE id = $1::uuid`,
		"repoint a colleague's eID":   `UPDATE registry.user_eid_identities SET user_etsi = 'somebody else' WHERE user_id = $1::uuid`,
		"unlink a colleague's eID":    `DELETE FROM registry.user_eid_identities WHERE user_id = $1::uuid`,
		"delete a colleague":          `DELETE FROM registry.users WHERE id = $1::uuid`,
	} {
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		tag, err := sp.Exec(ctx, statement, colleague)
		switch {
		case err != nil && !isInsufficientPrivilege(err):
			t.Errorf("%s: want no rows or 42501, got %v", what, err)
		case err == nil && tag.RowsAffected() != 0:
			t.Errorf("a person could %s (%d rows) — user_updates_self/user_deletes_self are missing", what, tag.RowsAffected())
		}
		_ = sp.Rollback(ctx)
	}
	// Read back on the columns a colleague may still see (00134 took
	// password_hash away; the zero-row UPDATE above is what says the hash
	// stayed).
	var email, etsi string
	if err := tx.QueryRow(ctx,
		`SELECT u.email, e.user_etsi FROM registry.users u
		   JOIN registry.user_eid_identities e ON e.user_id = u.id WHERE u.id = $1::uuid`,
		colleague).Scan(&email, &etsi); err != nil {
		t.Fatalf("read the colleague back: %v", err)
	}
	if email != fmt.Sprintf("colleague-%d@rewrite.test", stamp) || etsi != fmt.Sprintf("etsi-colleague-%d", stamp) {
		t.Errorf("the colleague's row was rewritten: email=%q user_etsi=%q", email, etsi)
	}

	// Nor may one link an identity to a colleague's account (user_inserts_self).
	sp, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sp.Exec(ctx,
		`INSERT INTO registry.user_sso_identities (user_id, issuer, subject, email)
		 VALUES ($1::uuid, 'https://issuer.test', $2, 'planted@rewrite.test')`,
		colleague, fmt.Sprintf("planted-%d", stamp)); !isInsufficientPrivilege(err) {
		t.Errorf("linking a sign-in identity to a colleague's account: want 42501, got %v", err)
	}
	_ = sp.Rollback(ctx)

	// And the person's own rows stay theirs to write: the text they edit on
	// their profile, and their eID link.
	for what, write := range map[string]struct {
		sql  string
		args []any
	}{
		"rename themselves": {`UPDATE registry.users SET name = 'renamed by myself' WHERE id = $1::uuid`, nil},
		"change their own username": {`UPDATE registry.users SET username = $2 WHERE id = $1::uuid`,
			[]any{fmt.Sprintf("me%d", stamp%1_000_000_000)}},
		"change their own settings": {`UPDATE registry.users SET phone = '', locale = 'en', timezone = 'Asia/Ulaanbaatar' WHERE id = $1::uuid`, nil},
		"change their proven e-mail": {`UPDATE registry.users SET email = $2 WHERE id = $1::uuid`,
			[]any{fmt.Sprintf("person-%d@moved.test", stamp)}},
		"refresh their own eID": {`UPDATE registry.user_eid_identities SET last_seen_at = NOW() WHERE user_id = $1::uuid`, nil},
	} {
		tag, err := tx.Exec(ctx, write.sql, append([]any{user}, write.args...)...)
		if err != nil {
			t.Fatalf("a person cannot %s: %v", what, err)
		}
		if tag.RowsAffected() != 1 {
			t.Errorf("a person could not %s (%d rows)", what, tag.RowsAffected())
		}
	}

	// 00209: not the rest of their own row. Until then user_updates_self let
	// a bound session set its own password_hash, clear its own lockout, make
	// itself is_admin or move its own deletion date — past own_password, the
	// lockout and schedule_account_deletion. Those columns are the platform
	// path's (the password change, sign-in, the e-ID link) and the definer
	// functions'; a session neither inserts a person nor deletes one.
	for what, statement := range map[string]string{
		"set their own password hash":     `UPDATE registry.users SET password_hash = 'chosen by myself' WHERE id = $1::uuid`,
		"clear their own lockout":         `UPDATE registry.users SET locked_until = NULL, failed_login_attempts = 0 WHERE id = $1::uuid`,
		"make themselves an admin":        `UPDATE registry.users SET is_admin = TRUE WHERE id = $1::uuid`,
		"switch their own account on":     `UPDATE registry.users SET active = TRUE WHERE id = $1::uuid`,
		"set their own Gerege number":     `UPDATE registry.users SET ge_id = 1 WHERE id = $1::uuid`,
		"mark their password as set":      `UPDATE registry.users SET password_set_at = NOW() WHERE id = $1::uuid`,
		"cancel their own deletion":       `UPDATE registry.users SET deletion_scheduled_at = NULL WHERE id = $1::uuid`,
		"delete themselves":               `DELETE FROM registry.users WHERE id = $1::uuid`,
		"insert an account with their id": `INSERT INTO registry.users (id, email, password_hash, name) VALUES ($1::uuid, 'again@rewrite.test', 'x', 'Again')`,
	} {
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sp.Exec(ctx, statement, user); !isInsufficientPrivilege(err) {
			t.Errorf("a person could %s on the workspace role: want 42501, got %v", what, err)
		}
		_ = sp.Rollback(ctx)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO registry.user_sso_identities (user_id, issuer, subject, email)
		 VALUES ($1::uuid, 'https://issuer.test', $2, 'mine@rewrite.test')`,
		user, fmt.Sprintf("mine-%d", stamp)); err != nil {
		t.Errorf("a person cannot link a sign-in identity to their own account: %v", err)
	}
	tag, err := tx.Exec(ctx,
		`DELETE FROM registry.user_sso_identities WHERE user_id = $1::uuid AND subject = $2`,
		user, fmt.Sprintf("mine-%d", stamp))
	if err != nil || tag.RowsAffected() != 1 {
		t.Errorf("a person cannot unlink their own sign-in identity: %v (%d rows)", err, tag.RowsAffected())
	}
}

// 00111: audit_events' own `person_isolation`.
//
// A NULL-workspace audit row (audit.NoWorkspace — a platform-path act with no
// workspace) used to be unreadable by anybody standing on the workspace role,
// its own author included: `tenant_isolation`'s USING compares workspace_id to
// app.current_workspace, and NULL = NULL is UNKNOWN, not TRUE. This is the
// dashboard's own bug, asserted from the role it actually runs as.
func TestAUserReadsTheirOwnNullWorkspaceAuditRows(t *testing.T) {
	pool := userPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	userA := fmt.Sprintf("audit-a-%d", stamp)
	userB := fmt.Sprintf("audit-b-%d", stamp)

	insertNullWorkspaceRow := func(userID string) string {
		t.Helper()
		var id string
		if err := tx.QueryRow(ctx,
			`INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource)
			 VALUES (NULL, $1, 'isolation.test', 'probe') RETURNING id::text`, userID).Scan(&id); err != nil {
			t.Fatalf("set up: %v", err)
		}
		return id
	}
	rowA := insertNullWorkspaceRow(userA)
	rowB := insertNullWorkspaceRow(userB)

	// A real workspace and a workspace-owned row, to prove the old policy is
	// untouched rather than replaced.
	var workspace string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		fmt.Sprintf("audit-tenant-%d", stamp)).Scan(&workspace); err != nil {
		t.Fatalf("set up: %v", err)
	}
	var workspaceRow string
	if err := tx.QueryRow(ctx,
		`INSERT INTO workspace.audit_events (workspace_id, user_id, action, resource)
		 VALUES ($1::uuid, $2, 'isolation.test', 'probe') RETURNING id::text`,
		workspace, userA).Scan(&workspaceRow); err != nil {
		t.Fatalf("set up: %v", err)
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	bind := func(workspaceID, userID string) {
		t.Helper()
		if _, err := tx.Exec(ctx,
			`SELECT set_config('app.current_workspace', $1, true), set_config('app.allowed_workspaces', '', true),
			        set_config('app.current_user', $2, true)`, workspaceID, userID); err != nil {
			t.Fatalf("bind: %v", err)
		}
	}
	visible := func(id string) bool {
		t.Helper()
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace.audit_events WHERE id = $1::uuid`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}

	// The person path: no workspace at all, bound as the row's own author.
	bind("", userA)
	if !visible(rowA) {
		t.Error("a person cannot read their own NULL-workspace audit row — the bug this migration fixes")
	}
	if visible(rowB) {
		t.Error("a person can read another person's NULL-workspace audit row")
	}

	// A real workspace set: the old tenant_isolation policy still governs the
	// tenant-owned row, and person_isolation still refuses another person's
	// NULL-workspace row rather than widening into "anybody in this workspace".
	bind(workspace, userA)
	if !visible(workspaceRow) {
		t.Error("a workspace member cannot read their own workspace-scoped audit row")
	}
	if visible(rowB) {
		t.Error("setting a real workspace let a person read another person's NULL-workspace audit row")
	}
}

// The deployment's signing key is not the workspace role's to read or to rotate.
// Every id_token this platform issues is trusted because of that key.
func TestTheWorkspaceRoleCannotReachTheSigningKey(t *testing.T) {
	pool := userPool(t)
	ctx := context.Background()

	for _, privilege := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
		var allowed bool
		if err := pool.QueryRow(ctx,
			`SELECT has_table_privilege('gerege_nexus_workspace', 'registry.oauth2_signing_keys', $1)`,
			privilege).Scan(&allowed); err != nil {
			t.Fatal(err)
		}
		if allowed {
			t.Errorf("the workspace role may %s the deployment's signing key", privilege)
		}
	}
}

// isInsufficientPrivilege reports a row-level-security or grant refusal (42501).
func isInsufficientPrivilege(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42501"
}
