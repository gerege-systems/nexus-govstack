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

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// A conversation is its author's, in the workspace it was started in.
//
// owner_isolation reads both: a colleague in the same workspace, the
// workspace's own administrators (who act through the same role) and the
// author signed in to another of their workspaces all see nothing, and none of
// them can write a message into it.
func TestAConversationIsItsAuthorsInItsWorkspace(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	var home, other, author, colleague, conversation string
	for _, step := range []struct {
		sql  string
		args []any
		into *string
	}{
		{`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`, []any{fmt.Sprintf("chat-a-%d", stamp)}, &home},
		{`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`, []any{fmt.Sprintf("chat-b-%d", stamp)}, &other},
		{`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'A') RETURNING id::text`, []any{fmt.Sprintf("chat-a-%d@isolation.test", stamp)}, &author},
		{`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'C') RETURNING id::text`, []any{fmt.Sprintf("chat-c-%d@isolation.test", stamp)}, &colleague},
	} {
		if err := tx.QueryRow(ctx, step.sql, step.args...).Scan(step.into); err != nil {
			t.Fatalf("set up: %v", err)
		}
	}
	for _, m := range [][2]string{{home, author}, {other, author}, {home, colleague}} {
		if _, err := tx.Exec(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`, m[0], m[1]); err != nil {
			t.Fatalf("make a membership: %v", err)
		}
	}

	// as becomes the workspace role the way dbguard binds it, runs fn in a
	// savepoint and undoes the binding.
	as := func(workspace, user string, fn func(pgx.Tx) error) error {
		sp, err := tx.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sp.Rollback(ctx) }()
		if _, err := sp.Exec(ctx, `SELECT set_config('role', 'gerege_nexus_workspace', true),
			set_config('app.current_workspace', $1, true), set_config('app.current_user', $2, true)`, workspace, user); err != nil {
			t.Fatal(err)
		}
		if err := fn(sp); err != nil {
			return err
		}
		return sp.Commit(ctx)
	}
	if err := as(home, author, func(q pgx.Tx) error {
		if err := q.QueryRow(ctx, `INSERT INTO workspace.conversations (workspace_id, user_id, title)
			VALUES ($1::uuid, $2::uuid, 'plans') RETURNING id::text`, home, author).Scan(&conversation); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `INSERT INTO workspace.messages (conversation_id, workspace_id, user_id, role, content)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 'user', 'hello')`, conversation, home, author)
		return err
	}); err != nil {
		t.Fatalf("the author could not start a conversation: %v", err)
	}

	seen := func(workspace, user string) (n int) {
		_ = as(workspace, user, func(q pgx.Tx) error {
			return q.QueryRow(ctx, `SELECT (SELECT count(*) FROM workspace.conversations) + (SELECT count(*) FROM workspace.messages)`).Scan(&n)
		})
		return n
	}
	if n := seen(home, author); n != 2 {
		t.Errorf("the author reads %d rows of their own conversation; want 2", n)
	}
	if n := seen(home, colleague); n != 0 {
		t.Errorf("a colleague in the same workspace reads %d rows of somebody's conversation", n)
	}
	if n := seen(other, author); n != 0 {
		t.Errorf("the author, signed in to another workspace, reads %d rows of this one's conversation", n)
	}
	if err := as(home, colleague, func(q pgx.Tx) error {
		_, err := q.Exec(ctx, `INSERT INTO workspace.messages (conversation_id, workspace_id, user_id, role, content)
			VALUES ($1::uuid, $2::uuid, $3::uuid, 'user', 'mine now')`, conversation, home, author)
		return err
	}); err == nil {
		t.Error("a colleague wrote a message into somebody else's conversation")
	}
}
