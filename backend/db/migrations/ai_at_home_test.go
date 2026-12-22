/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// A person asks the assistant at home (00180): /ai/* require ai.read, which
// was never registered, so only an administrator — and nobody is one at home —
// got past the check. A home's own role carries it now.
func TestAHomesUserMayAskTheAssistant(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)

	workspaceID := uuid.New().String()
	var ownerID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Home owner') RETURNING id`,
		"zz-home-"+workspaceID[:8]+"@example.test").Scan(&ownerID); err != nil {
		t.Fatalf("create the person: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM registry.users WHERE id = $1`, ownerID) })
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.workspaces (id, slug, name, type, owner_user_id) VALUES ($1, $2, $2, 'personal', $3)`,
		workspaceID, "zz-home-"+workspaceID[:8], ownerID); err != nil {
		t.Fatalf("create the home: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM registry.workspaces WHERE id = $1`, workspaceID) })

	var granted bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM workspace.role_permissions rp
		                 JOIN workspace.roles r ON r.id = rp.role_id
		                 JOIN registry.permissions p ON p.id = rp.permission_id
		                WHERE r.workspace_id = $1 AND r.code = 'user' AND p.code = 'ai.read')`,
		workspaceID).Scan(&granted); err != nil {
		t.Fatalf("read the home's grants: %v", err)
	}
	if !granted {
		t.Fatal("a home's user role does not hold ai.read: the person at home cannot ask the assistant")
	}
}
