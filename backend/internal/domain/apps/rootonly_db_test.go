/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// A RootOnly permission reaches the workspace's root role and nothing else — not
// the admin role every other permission goes to, not a default role — and one
// an older install had handed the admin role is taken back from it.
func TestARootOnlyPermissionIsGrantedOnlyToRoot(t *testing.T) {
	pool := testutil.DB(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	seal, read := fmt.Sprintf("zzroot%d.seal", stamp), fmt.Sprintf("zzroot%d.read", stamp)
	var workspaceID, adminRoleID string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, 'Root probe') RETURNING id::text`,
		fmt.Sprintf("zzroot-%d", stamp)).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx,
		`SELECT id::text FROM workspace.roles WHERE workspace_id = $1 AND code = 'admin'`, workspaceID).Scan(&adminRoleID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workspace.roles (workspace_id, code, name, is_system) VALUES ($1, 'root', 'Root', TRUE)`, workspaceID); err != nil {
		t.Fatal(err)
	}
	// What an install from before the module said RootOnly left behind.
	if _, err := tx.Exec(ctx, `INSERT INTO registry.permissions (code, name) VALUES ($1, 'Seal')`, seal); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO workspace.role_permissions (role_id, permission_id)
		SELECT $1, id FROM registry.permissions WHERE code = $2`, adminRoleID, seal); err != nil {
		t.Fatal(err)
	}

	app := catalog.CatalogApp{ID: "mn.test.rootprobe", Manifest: catalog.Manifest{
		ID: "mn.test.rootprobe", Type: catalog.TypeExternal,
		Permissions: []nexus.PermissionDefinition{
			{Code: seal, Name: "Seal", RootOnly: true},
			{Code: read, Name: "Read"},
		},
	}}
	// Registered first, as installOrUpgrade does before its transaction; on the
	// test's transaction here, so the probe rolls back with everything else.
	if err := registerAppPermissions(ctx, tx, app); err != nil {
		t.Fatal(err)
	}
	if err := (&AppInstaller{}).grantAppPermissions(ctx, tx, workspaceID, adminRoleID, app, nil); err != nil {
		t.Fatal(err)
	}

	holders := func(code string) []string {
		t.Helper()
		rows, err := tx.Query(ctx, `
			SELECT r.code FROM workspace.role_permissions rp
			  JOIN workspace.roles r ON r.id = rp.role_id
			  JOIN registry.permissions p ON p.id = rp.permission_id
			 WHERE r.workspace_id = $1 AND p.code = $2 ORDER BY r.code`, workspaceID, code)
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
	if got := holders(seal); !slices.Equal(got, []string{"root"}) {
		t.Errorf("the root-only permission is held by %v, want only root", got)
	}
	if got := holders(read); !slices.Equal(got, []string{"admin", "manager", "user"}) {
		t.Errorf("an ordinary .read permission is held by %v", got)
	}
	var rootOnly bool
	if err := tx.QueryRow(ctx, `SELECT root_only FROM registry.permissions WHERE code = $1`, seal).Scan(&rootOnly); err != nil || !rootOnly {
		t.Errorf("the permission row was not marked root_only (%v)", err)
	}
}
