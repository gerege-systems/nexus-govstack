/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package directory answers who belongs to a workspace, for modules.
//
// The queries were in domain/workspace/postgres, which is to say a module
// was reading `users`, `memberships`, `roles`, `membership_roles` and `workspaces`
// with its own SQL. Those are the platform's most careful tables — a query that
// forgets a workspace clause on `memberships` hands one workspace the names of
// another's staff — and a module reading them is a dependency on the platform's
// schema that no compiler sees.
//
// So the SQL lives here, beside the tables, and modules ask nexus.Directory.
package directory

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// New builds the directory over the platform's pool.
//
// Every query is bound to the caller's workspace by dbguard before it runs,
// so the workspace arguments here narrow a set the row-level policy has already
// closed — belt and braces, in the order that leaves the braces load-bearing.
func New(db *pgxpool.Pool) nexus.Directory { return store{db} }

type store struct{ db *pgxpool.Pool }

func (s store) People(ctx context.Context, workspaceIDs []string) ([]nexus.DirectoryUser, error) {
	rows, err := s.db.Query(ctx,
		`SELECT ms.id::text, u.id::text, u.name, u.email, u.phone,
		        ms.active, u.is_admin, to_char(ms.created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'),
		        COALESCE(ARRAY_AGG(r.code) FILTER (WHERE r.code IS NOT NULL), '{}'),
		        ms.workspace_id::text, tn.name
		   FROM workspace.members ms
		   JOIN registry.users u ON u.id = ms.user_id
		   JOIN registry.workspaces tn ON tn.id = ms.workspace_id
		   LEFT JOIN workspace.member_roles mr ON mr.member_id = ms.id
		   LEFT JOIN workspace.roles r ON r.id = mr.role_id
		  WHERE ms.workspace_id = ANY($1::uuid[])
		  GROUP BY ms.id, u.id, tn.name
		  ORDER BY tn.name, ms.active DESC, u.name
		  LIMIT $2`, workspaceIDs, nexus.DirectoryPeopleLimit)
	if err != nil {
		return nil, fmt.Errorf("read the directory: %w", err)
	}
	people, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (nexus.DirectoryUser, error) {
		var user nexus.DirectoryUser
		err := row.Scan(&user.MemberID, &user.UserID, &user.Name,
			&user.Email, &user.Phone, &user.Active, &user.IsAdmin,
			&user.JoinedAt, &user.Roles, &user.WorkspaceID, &user.WorkspaceName)
		return user, err
	})
	if err != nil {
		return nil, fmt.Errorf("read the directory: %w", err)
	}
	return people, nil
}

func (s store) Member(ctx context.Context, workspaceID, memberID string) (nexus.DirectoryMember, error) {
	var found nexus.DirectoryMember
	err := s.db.QueryRow(ctx,
		`SELECT ms.user_id::text, u.is_admin, ms.active
		   FROM workspace.members ms JOIN registry.users u ON u.id = ms.user_id
		  WHERE ms.id = $1 AND ms.workspace_id = $2`,
		memberID, workspaceID).Scan(&found.UserID, &found.IsAdmin, &found.Active)
	if err != nil {
		return nexus.DirectoryMember{}, fmt.Errorf("read the membership: %w", err)
	}
	return found, nil
}

// NewMemberCheck builds nexus.MemberCheck over the platform's pool, bound by
// dbguard like New.
func NewMemberCheck(db *pgxpool.Pool) nexus.MemberCheck { return store{db} }

// IsActiveMember is one lookup on the (workspace_id, user_id) unique index. An id
// that is not a uuid is nobody, and answered as such rather than sent to the
// database to fail on.
func (s store) IsActiveMember(ctx context.Context, workspaceID, userID string) (bool, error) {
	if _, err := uuid.Parse(workspaceID); err != nil {
		return false, nil //nolint:nilerr // not a uuid: nobody, which is an answer, not a failure
	}
	if _, err := uuid.Parse(userID); err != nil {
		return false, nil //nolint:nilerr // not a uuid: nobody, which is an answer, not a failure
	}
	var active bool
	err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace.members
		                 WHERE workspace_id = $1::uuid AND user_id = $2::uuid AND active)`,
		workspaceID, userID).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("check the membership: %w", err)
	}
	return active, nil
}

func (s store) CountAdmins(ctx context.Context, workspaceID, exceptMemberID string) (int, error) {
	var count int
	err := s.db.QueryRow(ctx,
		`SELECT count(*) FROM workspace.members ms
		   JOIN registry.users u ON u.id = ms.user_id
		  WHERE ms.workspace_id = $1 AND ms.active AND u.is_admin AND ms.id <> $2`,
		workspaceID, exceptMemberID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count the administrators: %w", err)
	}
	return count, nil
}

// SetActive switches a membership on or off. Switching it off ends the person's
// sessions in that workspace in the same statement: a deactivation that
// waited for the session to expire would leave somebody who has been let go
// working for up to twelve hours. Sessions elsewhere are untouched — the
// workspace's say reaches only its own — and session.Resolve drops the
// workspace from any wider read set on the next request.
//
// Switching it off also revokes the workspace's open invitations for that
// person (workspace.member_invitations), in the same transaction: an
// invitation written before the deactivation must not bring them back. The
// match is by the person's e-mail address, through
// workspace.revoke_member_invitations_of — bound to the session's own
// workspace and to a membership that is switched off.
func (s store) SetActive(ctx context.Context, workspaceID, memberID string, active bool) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var userID string
	err = tx.QueryRow(ctx,
		`WITH changed AS (
		    UPDATE workspace.members SET active = $3::boolean,
		           deactivated_at = CASE WHEN $3::boolean THEN NULL ELSE NOW() END
		     WHERE id = $1 AND workspace_id = $2
		    RETURNING user_id, workspace_id
		), revoked AS (
		    UPDATE workspace.sessions s SET revoked_at = NOW()
		      FROM changed c
		     WHERE NOT $3::boolean AND s.user_id = c.user_id AND s.workspace_id = c.workspace_id
		       AND s.revoked_at IS NULL
		)
		SELECT user_id::text FROM changed`, memberID, workspaceID, active).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("change the membership: %w", err)
	}
	if !active {
		if err := revokeInvitationsOf(ctx, tx, memberID); err != nil {
			return false, fmt.Errorf("revoke the person's invitations: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("change the membership: %w", err)
	}
	return true, nil
}

// revokeOnPlatformPath is revoke_member_invitations_of's statement for a
// caller on the platform path (an app's job, a sweep), which the login role's
// platform_path policy admits and the function's grant does not.
const revokeOnPlatformPath = `
	UPDATE workspace.member_invitations i SET revoked_at = NOW()
	  FROM workspace.members m JOIN registry.users u ON u.id = m.user_id
	 WHERE m.id = $1::uuid AND NOT m.active AND i.workspace_id = m.workspace_id
	   AND i.revoked_at IS NULL AND i.accepted_at IS NULL AND i.declined_at IS NULL
	   AND i.email = lower(btrim(u.email))`

// revokeInvitationsOf revokes a switched-off member's open invitations in
// that workspace, inside tx, by the role tx is bound to (dbguard): a
// request in the workspace through the session-bound definer, the platform
// path with a plain update. Any other role holds
// neither, and the deactivation stands without it — an invitation never brings
// back a membership switched off after it was written (accounts.admit).
func revokeInvitationsOf(ctx context.Context, tx pgx.Tx, memberID string) error {
	var role string
	if err := tx.QueryRow(ctx, `SELECT coalesce(current_setting('role', true), 'none')`).Scan(&role); err != nil {
		return err
	}
	var err error
	switch role {
	case dbguard.WorkspaceRole:
		_, err = tx.Exec(ctx, `SELECT workspace.revoke_member_invitations_of($1::uuid)`, memberID)
	case "none":
		_, err = tx.Exec(ctx, revokeOnPlatformPath, memberID)
	}
	return err
}

// ErrNoSuchMember is what a caller gets when the workspace has no such
// row. Kept as pgx's own sentinel rather than wrapped into a new one: a caller
// that wants to tell "not found" from "the database is down" already compares
// against it, and inventing a second name for the same condition is how two
// halves of a codebase come to disagree about which one means what.
var ErrNoSuchMember = pgx.ErrNoRows
