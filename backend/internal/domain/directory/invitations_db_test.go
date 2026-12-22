/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package directory_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/directory"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// Switching somebody's membership off revokes their open invitations in that
// workspace (workspace.revoke_member_invitations_of, matched by e-mail), so that an
// invitation written before cannot bring them back; another workspace's
// invitation for the same person is not that workspace's to revoke. Run as
// the request runs (testutil.AppPool bound to the workspace) and as an
// app's job runs (the same pool on the platform path).
func TestDeactivatingAMemberRevokesTheUsersInvitationsThere(t *testing.T) {
	ctx := context.Background()
	owner := testutil.DB(t)
	app := testutil.AppPool(t)
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	email := "dirinvite-" + suffix + "@example.mn"

	var userID string
	if err := owner.QueryRow(ctx, `INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 't') RETURNING id::text`,
		strings.ToUpper(email)).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = owner.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, userID) })
	orgs := make([]string, 2)
	invitations := make([]string, 2)
	for i := range orgs {
		if err := owner.QueryRow(ctx, `INSERT INTO registry.workspaces (name, slug) VALUES ($1, $1) RETURNING id::text`,
			fmt.Sprintf("dirinvite-%s-%d", suffix, i)).Scan(&orgs[i]); err != nil {
			t.Fatal(err)
		}
		org := orgs[i]
		t.Cleanup(func() { _, _ = owner.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1`, org) })
		if err := owner.QueryRow(ctx, `INSERT INTO workspace.member_invitations (workspace_id, email, expires_at)
			VALUES ($1, $2, now() + interval '1 day') RETURNING id::text`, org, email).Scan(&invitations[i]); err != nil {
			t.Fatal(err)
		}
	}
	var memberID string
	if err := owner.QueryRow(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2) RETURNING id::text`,
		orgs[0], userID).Scan(&memberID); err != nil {
		t.Fatal(err)
	}

	changed, err := directory.New(app).SetActive(testutil.WorkspaceContext(orgs[0], userID), orgs[0], memberID, false)
	if err != nil || !changed {
		t.Fatalf("SetActive changed=%v err=%v", changed, err)
	}
	revoked := func(id string) (done bool) {
		t.Helper()
		if err := owner.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM workspace.member_invitations WHERE id = $1`,
			id).Scan(&done); err != nil {
			t.Fatal(err)
		}
		return done
	}
	if !revoked(invitations[0]) {
		t.Fatal("the deactivating workspace's invitation is still open")
	}
	if revoked(invitations[1]) {
		t.Fatal("another workspace's invitation was revoked")
	}

	// The function is the session's own workspace's only: bound to the
	// second workspace, it refuses the first one's membership.
	if _, err := app.Exec(testutil.WorkspaceContext(orgs[1], userID),
		`SELECT workspace.revoke_member_invitations_of($1::uuid)`, memberID); err == nil {
		t.Fatal("a session revoked invitations in another workspace")
	}

	// Off the request path — an app's job on the platform path, which holds no
	// EXECUTE on the function — the deactivation still happens and still
	// revokes, through the login role's platform_path policy.
	var second string
	if err := owner.QueryRow(ctx, `INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2) RETURNING id::text`,
		orgs[1], userID).Scan(&second); err != nil {
		t.Fatal(err)
	}
	changed, err = directory.New(app).SetActive(context.Background(), orgs[1], second, false)
	if err != nil || !changed {
		t.Fatalf("SetActive on the platform path changed=%v err=%v", changed, err)
	}
	if !revoked(invitations[1]) {
		t.Fatal("on the platform path the invitation is still open")
	}
}
