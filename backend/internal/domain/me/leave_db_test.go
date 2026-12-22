/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/me"
)

// The founder deletes and restores their workspace; nobody else can; an
// account cannot leave a workspace with no admin, and signing in again
// takes an account deletion back.
func TestAFounderAndAUserLeave(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()
	store := me.New(pool)
	_, founder := seedUser(t, pool)
	_, stranger := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	var workspaceID string
	if err := pool.QueryRow(ctx,
		`SELECT registry.create_team($1::uuid, $2)::text`,
		founder, "Leaving "+suffix).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
	})

	if _, err := store.DeleteAccount(ctx, founder); !errors.As(err, new(*me.SoleAdminError)) {
		t.Fatalf("the only admin left their workspace behind: %v", err)
	}
	if _, err := store.DeleteWorkspace(ctx, stranger, workspaceID); !errors.Is(err, me.ErrNotFounder) {
		t.Fatalf("a stranger deleted the workspace: %v", err)
	}

	if _, err := store.DeleteWorkspace(ctx, founder, workspaceID); err != nil {
		t.Fatalf("the founder could not delete: %v", err)
	}
	if _, err := store.DeleteWorkspace(ctx, founder, workspaceID); !errors.Is(err, me.ErrAlreadyScheduled) {
		t.Errorf("deleted twice: %v", err)
	}
	orgs, err := store.FoundedWorkspaces(ctx, founder)
	if err != nil || len(orgs) != 1 || orgs[0].DeletionScheduledAt == nil || !orgs[0].Restorable {
		t.Fatalf("founded after deleting: %+v, %v", orgs, err)
	}
	if err := store.RestoreWorkspace(ctx, stranger, workspaceID); !errors.Is(err, me.ErrNotFounder) {
		t.Errorf("a stranger restored it: %v", err)
	}
	if err := store.RestoreWorkspace(ctx, founder, workspaceID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	var suspended bool
	if err := pool.QueryRow(ctx,
		`SELECT suspended_at IS NOT NULL OR deletion_scheduled_at IS NOT NULL FROM registry.workspaces WHERE id = $1::uuid`,
		workspaceID).Scan(&suspended); err != nil || suspended {
		t.Errorf("restored workspace still suspended or scheduled: %v %v", suspended, err)
	}

	// An operator's deletion is not the founder's to take back.
	if _, err := pool.Exec(ctx,
		`UPDATE registry.workspaces SET deletion_scheduled_at = NOW(), suspended_at = NOW(),
		        suspension_reason = 'scheduled for deletion' WHERE id = $1::uuid`, workspaceID); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreWorkspace(ctx, founder, workspaceID); !errors.Is(err, me.ErrNotFounder) {
		t.Errorf("the founder undid an operator's deletion: %v", err)
	}

	// With the workspace on its way out, the account may go; a sign-in
	// takes that back.
	if _, err := store.DeleteAccount(ctx, founder); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, auth_method, expires_at)
		 VALUES ($1, $2::uuid, $3::uuid, 'password', NOW() + INTERVAL '1 hour')`,
		"leave-"+suffix, founder, workspaceID); err != nil {
		t.Fatal(err)
	}
	var scheduled bool
	if err := pool.QueryRow(ctx,
		`SELECT deletion_scheduled_at IS NOT NULL FROM registry.users WHERE id = $1::uuid`, founder).Scan(&scheduled); err != nil || scheduled {
		t.Errorf("signing in did not keep the account: %v %v", scheduled, err)
	}
}

// A member leaves a team: the membership is switched off, their roles go and
// their sessions there end. The owner cannot leave, nor can the last admin
// who can act, and leaving a team one is not in is refused.
func TestAMemberLeavesATeam(t *testing.T) {
	pool := openPool(t)
	ctx := context.Background()
	store := me.New(pool)
	_, founder := seedUser(t, pool)
	_, staff := seedUser(t, pool)
	_, stranger := seedUser(t, pool)

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	var workspaceID string
	if err := pool.QueryRow(ctx, `SELECT registry.create_team($1::uuid, $2)::text`, founder, "Team "+suffix).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id = $1::uuid`, workspaceID)
	})
	var memberID string
	if err := pool.QueryRow(ctx, `
		WITH m AS (INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1, $2) RETURNING id)
		INSERT INTO workspace.member_roles (member_id, role_id)
		SELECT m.id, r.id FROM m, workspace.roles r WHERE r.workspace_id = $1 AND r.code = 'admin'
		RETURNING member_id::text`, workspaceID, staff).Scan(&memberID); err != nil {
		t.Fatal(err)
	}

	if err := store.LeaveWorkspace(ctx, founder, workspaceID); !errors.Is(err, me.ErrOwnerStays) {
		t.Fatalf("the owner left: %v", err)
	}
	if err := store.LeaveWorkspace(ctx, stranger, workspaceID); !errors.Is(err, me.ErrNotTeamMember) {
		t.Fatalf("a stranger left: %v", err)
	}
	if err := store.LeaveWorkspace(ctx, staff, "not-a-uuid"); !errors.Is(err, me.ErrNotTeamMember) {
		t.Fatalf("a malformed id: %v", err)
	}

	// With the owner no longer an admin, the staff admin is the last.
	if _, err := pool.Exec(ctx, `
		DELETE FROM workspace.member_roles mr USING workspace.members m, workspace.roles r
		 WHERE mr.member_id = m.id AND r.id = mr.role_id AND m.workspace_id = $1 AND m.user_id = $2 AND r.code = 'admin'`,
		workspaceID, founder); err != nil {
		t.Fatal(err)
	}
	if err := store.LeaveWorkspace(ctx, staff, workspaceID); !errors.Is(err, me.ErrLastAdmin) {
		t.Fatalf("the last admin left: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace.member_roles (member_id, role_id)
		SELECT m.id, r.id FROM workspace.members m JOIN workspace.roles r ON r.workspace_id = m.workspace_id AND r.code = 'admin'
		 WHERE m.workspace_id = $1 AND m.user_id = $2`, workspaceID, founder); err != nil {
		t.Fatal(err)
	}

	if err := store.LeaveWorkspace(ctx, staff, workspaceID); err != nil {
		t.Fatalf("leave: %v", err)
	}
	var active bool
	var roles int
	if err := pool.QueryRow(ctx, `SELECT active, (SELECT count(*) FROM workspace.member_roles WHERE member_id = $1::uuid)
		FROM workspace.members WHERE id = $1::uuid`, memberID).Scan(&active, &roles); err != nil || active || roles != 0 {
		t.Fatalf("after leaving: active %v, roles %d, %v", active, roles, err)
	}
	if err := store.LeaveWorkspace(ctx, staff, workspaceID); !errors.Is(err, me.ErrNotTeamMember) {
		t.Fatalf("left twice: %v", err)
	}
}
