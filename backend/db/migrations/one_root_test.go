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
)

// 00194: the founder is the workspace's root, it is the only member who
// can be, and a root-only permission reaches no other role of a new workspace.
func TestAnWorkspaceHasOneRootItsFounder(t *testing.T) {
	pool := schemaPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	founder, other := twoPeople(t, tx)
	stamp := time.Now().UnixNano()
	seal := fmt.Sprintf("zz_root_probe_%d.seal", stamp)
	if _, err := tx.Exec(ctx,
		`INSERT INTO registry.permissions (code, name, root_only) VALUES ($1, 'Seal', TRUE)`, seal); err != nil {
		t.Fatal(err)
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatal(err)
	}
	bindSession(t, tx, "", founder)
	var workspaceID string
	if err := tx.QueryRow(ctx, `SELECT registry.create_team($1::uuid, $2)::text`,
		founder, fmt.Sprintf("Root %d", stamp)).Scan(&workspaceID); err != nil {
		t.Fatalf("found: %v", err)
	}
	if _, err := tx.Exec(ctx, `RESET ROLE`); err != nil {
		t.Fatal(err)
	}

	holders := func(code string) []string {
		t.Helper()
		rows, err := tx.Query(ctx, `
			SELECT r.code FROM workspace.role_permissions rp
			  JOIN workspace.roles r ON r.id = rp.role_id
			  JOIN registry.permissions p ON p.id = rp.permission_id
			 WHERE r.workspace_id = $1::uuid AND p.code = $2 ORDER BY r.code`, workspaceID, code)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			out = append(out, c)
		}
		return out
	}
	if got := holders(seal); len(got) != 1 || got[0] != "root" {
		t.Errorf("a root-only permission is held by %v in a new workspace, want only root", got)
	}

	var isRoot bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM workspace.members m
		                 JOIN workspace.member_roles mr ON mr.member_id = m.id
		                 JOIN workspace.roles r ON r.id = mr.role_id
		                WHERE m.workspace_id = $1::uuid AND m.user_id = $2::uuid AND r.code = 'root' AND r.is_system)`,
		workspaceID, founder).Scan(&isRoot); err != nil {
		t.Fatal(err)
	}
	if !isRoot {
		t.Fatal("the founder is not the workspace's root")
	}

	var member string
	if err := tx.QueryRow(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid) RETURNING id::text`,
		workspaceID, other).Scan(&member); err != nil {
		t.Fatal(err)
	}
	nested, err := tx.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = nested.Exec(ctx, `
		INSERT INTO workspace.member_roles (member_id, role_id)
		SELECT $1::uuid, id FROM workspace.roles WHERE workspace_id = $2::uuid AND code = 'root'`, member, workspaceID)
	_ = nested.Rollback(ctx)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" || pgErr.Hint != "root" {
		t.Errorf("a second root: want unique_violation with hint root, got %v", err)
	}
}
