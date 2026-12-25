/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/testutil"
)

// What a brand-new workspace's manager and user can do on the day it is made:
// use what the platform itself has.
//
// seed_workspace_access_roles() is a trigger, so this is not a migration's
// history — it runs every time a workspace is created. A code an app registered
// is not its to hand out: whether manager and user have it is the app's own
// answer, given when the app is installed, and for an administrators-only code
// that answer is no.
func TestANewWorkspacesDefaultGrantsAreThePlatformsOwn(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)

	// Codes an app installed elsewhere left in the registry. Named so they
	// cannot collide with a real one.
	probes := []string{"zz_probe.read", "zz_probe.manage"}
	for _, code := range probes {
		if _, err := pool.Exec(ctx,
			`INSERT INTO registry.permissions (id, code, name, description) VALUES ($1,$2,$3,$4)
			 ON CONFLICT (code) DO NOTHING`, uuid.New().String(), code, code, code); err != nil {
			t.Fatalf("insert the probe permission %s: %v", code, err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM registry.permissions WHERE code = ANY($1)`, probes)
	})

	workspaceID := uuid.New().String()
	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.workspaces (id, slug, name) VALUES ($1, $2, $2)`,
		workspaceID, "zz-probe-"+workspaceID[:8]); err != nil {
		t.Fatalf("create the workspace: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM registry.workspaces WHERE id = $1`, workspaceID) })

	granted := func(role string, among ...string) []string {
		rows, err := pool.Query(ctx, `
			SELECT p.code FROM workspace.role_permissions rp
			  JOIN workspace.roles r ON r.id = rp.role_id
			  JOIN registry.permissions p ON p.id = rp.permission_id
			 WHERE r.workspace_id = $1 AND r.code = $2 AND ($3::text[] IS NULL OR p.code = ANY($3))
			 ORDER BY p.code`, workspaceID, role, among)
		if err != nil {
			t.Fatalf("read the %s grants: %v", role, err)
		}
		codes, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return codes
	}

	if got, want := granted("manager"), []string{"ai.read", "workspace.manage", "workspace.read"}; !slices.Equal(got, want) {
		t.Errorf("a new workspace's manager holds %v, want %v", got, want)
	}
	if got, want := granted("user"), []string{"ai.read", "workspace.read"}; !slices.Equal(got, want) {
		t.Errorf("a new workspace's user holds %v, want %v", got, want)
	}
	if got := granted("admin", probes...); len(got) != len(probes) {
		t.Errorf("a new workspace's administrator holds %v of the apps' codes, want them all", got)
	}
}

// A home is seeded with one role, and it is the one its owner actually gets.
//
// seed_tenant_access_roles() gives a workspace three roles so an
// administrator can hand different levels to different staff. A home has no
// staff: nobody but the owner will ever be a member, so two of the three are
// rows nobody is ever assigned. On a deployment with a million homes those two
// were most of the database — role_permissions reached 17 million rows and 2 GB
// of a 3.9 GB total, for workspaces with one member who owns them.
//
// Which one survives is not a preference. assign_default_membership_role()
// looks for the code 'user' and nothing else, so seeding 'admin' instead would
// leave the owner with no permissions at all in their own home. The two
// triggers are joined by that one string, and this test is what holds the joint
// together: it asserts the home owner's own platform permissions are exactly
// what a workspace's ordinary member gets.
func TestAHomeIsSeededWithTheRoleItsOwnerReceives(t *testing.T) {
	ctx := context.Background()
	pool := testutil.DB(t)

	suffix := uuid.NewString()[:12]
	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x',$2) RETURNING id::text`,
		"seedhome-"+suffix+"@example.mn", "Иргэн "+suffix).Scan(&userID); err != nil {
		t.Fatalf("make a citizen: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1::uuid`, userID)
	})

	var homeID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name, type, owner_user_id)
		 VALUES ($1,$2,'personal',$3::uuid) RETURNING id::text`,
		"seedhome-"+suffix, "Иргэн "+suffix, userID).Scan(&homeID); err != nil {
		t.Fatalf("make a home: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, homeID)
	})

	// A workspace alongside it, so "the home got one role" cannot pass
	// because the trigger stopped seeding anything at all.
	var orgID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1,$2) RETURNING id::text`,
		"seedorg-"+suffix, "Байгууллага "+suffix).Scan(&orgID); err != nil {
		t.Fatalf("make a workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, orgID)
	})

	codes := func(workspaceID string) []string {
		rows, err := pool.Query(ctx,
			`SELECT code FROM workspace.roles WHERE workspace_id = $1::uuid ORDER BY code`, workspaceID)
		if err != nil {
			t.Fatalf("read the roles: %v", err)
		}
		defer rows.Close()
		var found []string
		for rows.Next() {
			var code string
			if err := rows.Scan(&code); err != nil {
				t.Fatalf("scan a role: %v", err)
			}
			found = append(found, code)
		}
		return found
	}

	if got := codes(homeID); len(got) != 1 || got[0] != "user" {
		t.Errorf("a home was seeded with %v, want exactly [user]", got)
	}
	if got := codes(orgID); len(got) != 3 {
		t.Errorf("a workspace was seeded with %v, want three roles", got)
	}

	// The joint between the two triggers: the owner's membership has to find
	// the role that was seeded, or they hold nothing in their own home.
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid,$2::uuid)`,
		homeID, userID); err != nil {
		t.Fatalf("make the owner a member: %v", err)
	}

	granted := func(workspaceID, memberID string) int {
		var count int
		if err := pool.QueryRow(ctx,
			`SELECT count(*)
			   FROM workspace.members m
			   JOIN workspace.member_roles mr ON mr.member_id = m.id
			   JOIN workspace.role_permissions rp ON rp.role_id = mr.role_id
			   JOIN registry.permissions p ON p.id = rp.permission_id
			  WHERE m.workspace_id = $1::uuid AND m.user_id = $2::uuid
			    AND p.code IN ('ai.read', 'workspace.read', 'workspace.manage')`,
			workspaceID, memberID).Scan(&count); err != nil {
			t.Fatalf("count the permissions: %v", err)
		}
		return count
	}

	// The same person added to an ordinary workspace gets the same default
	// role, so the two counts are the compatibility assertion: a home owner is
	// no worse off than an employee on their first day.
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid,$2::uuid)`,
		orgID, userID); err != nil {
		t.Fatalf("add the person to the workspace: %v", err)
	}

	atHome, atWork := granted(homeID, userID), granted(orgID, userID)
	if atHome == 0 {
		t.Error("the home's owner holds no permissions at all in their own home")
	}
	if atHome != atWork {
		t.Errorf("the home owner holds %d permission(s), an ordinary member holds %d — "+
			"the two triggers no longer agree on a role code", atHome, atWork)
	}
}
