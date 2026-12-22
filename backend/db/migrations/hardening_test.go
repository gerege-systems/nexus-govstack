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
)

// The restrictive policies and column grants of 2026-12-20: what a member's
// connection may read it may not therefore rewrite. Each check runs as the
// workspace role, bound to one workspace and one person, the way a request
// runs (a_session_is_opened_for_oneself, own_rows_are_changed,
// own_rows_are_removed, a_persons_own).
func TestAMembersConnectionCannotRewriteWhatItMayOnlyRead(t *testing.T) {
	pool := migrationsPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	var workspace, me, other, client string
	for _, step := range []struct {
		sql  string
		args []any
		into *string
	}{
		{`INSERT INTO registry.workspaces (slug, name) VALUES ($1, 'hardening') RETURNING id::text`, []any{fmt.Sprintf("hardening-%d", stamp)}, &workspace},
		{`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Me') RETURNING id::text`, []any{fmt.Sprintf("me-%d@hardening.test", stamp)}, &me},
		{`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Other') RETURNING id::text`, []any{fmt.Sprintf("other-%d@hardening.test", stamp)}, &other},
		{`INSERT INTO workspace.oauth2_clients (client_id, client_name, workspace_id, app_id, client_type) VALUES ($1, 'Catalogue app', NULL, 'hardening-app', 'public') RETURNING client_id`, []any{fmt.Sprintf("catalog-%d", stamp)}, &client},
	} {
		if err := tx.QueryRow(ctx, step.sql, step.args...).Scan(step.into); err != nil {
			t.Fatalf("set up: %v", err)
		}
	}
	for _, member := range []string{me, other} {
		if _, err := tx.Exec(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`, workspace, member); err != nil {
			t.Fatalf("set up: %v", err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workspace.ai_prompts (prompt_key, content, workspace_id) VALUES ($1, 'platform', NULL)`,
		fmt.Sprintf("hardening-%d", stamp)); err != nil {
		t.Fatalf("set up: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workspace.oauth2_consents (user_id, client_id, workspace_id) VALUES ($1, $2, $3)`,
		other, client, workspace); err != nil {
		t.Fatalf("set up: %v", err)
	}

	for _, s := range []string{
		`SET LOCAL ROLE gerege_nexus_workspace`,
		fmt.Sprintf(`SELECT set_config('app.current_workspace', '%s', true)`, workspace),
		fmt.Sprintf(`SELECT set_config('app.current_user', '%s', true)`, me),
	} {
		if _, err := tx.Exec(ctx, s); err != nil {
			t.Fatal(err)
		}
	}

	// refused runs a statement in a savepoint and reports whether the
	// database refused it (an error), keeping the transaction usable.
	refused := func(sql string, args ...any) bool {
		t.Helper()
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = sp.Exec(ctx, sql, args...)
		_ = sp.Rollback(ctx)
		if err != nil {
			t.Logf("refused: %v", err)
		}
		return err != nil
	}
	// changed runs a statement and answers how many rows it touched.
	changed := func(sql string, args ...any) int64 {
		t.Helper()
		tag, err := tx.Exec(ctx, sql, args...)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return tag.RowsAffected()
	}

	// a_session_is_opened_for_oneself, and who a session belongs to is not written.
	if !refused(`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, expires_at) VALUES (repeat('a', 64), $1, $2, now() + interval '1 hour')`, other, workspace) {
		t.Error("a member's connection opened a session for somebody else")
	}
	if changed(`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, expires_at) VALUES (repeat('b', 64), $1, $2, now() + interval '1 hour')`, me, workspace) != 1 {
		t.Error("a member's connection could not open its own session")
	}
	if !refused(`UPDATE workspace.sessions SET user_id = $1 WHERE token_hash = repeat('b', 64)`, other) {
		t.Error("a member's connection rewrote whose session it is")
	}
	if changed(`UPDATE workspace.sessions SET revoked_at = now() WHERE token_hash = repeat('b', 64)`) != 1 {
		t.Error("a member's connection could not revoke a session")
	}

	// own_rows_are_changed and own_rows_are_removed: deployment-wide rows are read, not written.
	if n := changed(`UPDATE workspace.ai_prompts SET content = 'mine' WHERE workspace_id IS NULL AND prompt_key = $1`, fmt.Sprintf("hardening-%d", stamp)); n != 0 {
		t.Errorf("a member's connection changed %d deployment-wide prompts", n)
	}
	if n := changed(`DELETE FROM workspace.ai_prompts WHERE workspace_id IS NULL AND prompt_key = $1`, fmt.Sprintf("hardening-%d", stamp)); n != 0 {
		t.Errorf("a member's connection removed %d deployment-wide prompts", n)
	}
	if n := changed(`UPDATE workspace.oauth2_clients SET workspace_id = $1, app_id = NULL WHERE client_id = $2`, workspace, client); n != 0 {
		t.Errorf("a member's connection claimed %d catalogue clients", n)
	}
	if n := changed(`DELETE FROM workspace.ai_knowledge WHERE workspace_id IS NULL`); n != 0 {
		t.Errorf("a member's connection removed %d deployment-wide knowledge rows", n)
	}

	// a_persons_own: another member's consent is not even seen, and no token is minted for them.
	var seen int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM workspace.oauth2_consents WHERE user_id = $1`, other).Scan(&seen); err != nil || seen != 0 {
		t.Errorf("a member's connection sees %d of another member's consents (%v)", seen, err)
	}
	if !refused(`INSERT INTO workspace.oauth2_tokens (token_hash, token_type, client_id, workspace_id, user_id, expires_at) VALUES (repeat('c', 64), 'access', $1, $2, $3, now() + interval '1 hour')`, client, workspace, other) {
		t.Error("a member's connection minted a token for somebody else")
	}
	if !refused(`UPDATE workspace.oauth2_tokens SET user_id = $1`, me) {
		t.Error("a member's connection rewrote whose token it is")
	}

	// The workspace's own row: renamed, never suspended or handed over.
	if changed(`UPDATE registry.workspaces SET name = 'renamed' WHERE id = $1`, workspace) != 1 {
		t.Error("a member's connection could not rename its workspace")
	}
	for _, column := range []string{"suspended_at = now()", "deletion_scheduled_at = NULL", "owner_user_id = '" + me + "'", "type = 'personal'"} {
		if !refused(`UPDATE registry.workspaces SET `+column+` WHERE id = $1`, workspace) {
			t.Errorf("a member's connection set %s on its workspace", column)
		}
	}
}
