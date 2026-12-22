/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A team's members as Claude and ChatGPT teams show them: the owner (who
 * created it; root), its admins and its members. Anybody in the team reads the
 * list; an admin moves a person between admin and member, removes them, and
 * sees the pending invitations (invitations.go). The owner is neither demoted
 * nor removed, and a team always keeps an admin who can act.
 */

package access

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// holdsRootSQL is HoldsAdminSQL's twin for the owner: the membership aliased m
// holds its workspace's root role.
const holdsRootSQL = `EXISTS (SELECT 1 FROM workspace.member_roles root_mr
	JOIN workspace.roles root_r ON root_r.id = root_mr.role_id
	WHERE root_mr.member_id = m.id AND root_r.workspace_id = m.workspace_id AND root_r.code = 'root')`

type teamMember struct {
	MemberID string    `json:"member_id"`
	UserID   string    `json:"user_id"`
	Name     string    `json:"name"`
	Email    string    `json:"email"`
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

// HandleMembers: GET /workspace/members → {"members":[…],"truncated",
// "invitations"?}. The active members, owner first; the pending invitations
// only for an admin.
func (h *Handlers) HandleMembers(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := nexus.RequireWorkspace(w, r)
	if !ok {
		return
	}
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT m.id::text, u.id::text, u.name, u.email,
		       CASE WHEN `+holdsRootSQL+` THEN 'owner' WHEN `+auth.HoldsAdminSQL+` THEN 'admin' ELSE 'member' END AS role,
		       m.created_at
		  FROM workspace.members m JOIN registry.users u ON u.id = m.user_id
		 WHERE m.workspace_id = $1 AND m.active
		 ORDER BY CASE WHEN `+holdsRootSQL+` THEN 0 WHEN `+auth.HoldsAdminSQL+` THEN 1 ELSE 2 END, u.name, u.email
		 LIMIT $2`, workspaceID, maxOverviewRows+1)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to load the members")
		return
	}
	members, err := pgx.CollectRows(rows, pgx.RowToStructByPos[teamMember])
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the members")
		return
	}
	truncated := len(members) > maxOverviewRows
	if truncated {
		members = members[:maxOverviewRows]
	}
	out := map[string]any{"members": members, "truncated": truncated}
	if claims.IsAdmin {
		invitations, err := h.pendingInvitations(r.Context(), workspaceID)
		if err != nil {
			httpx.ServerError(w, r, err, "failed to load the invitations")
			return
		}
		out["invitations"] = invitations
	}
	httpx.JSON(w, http.StatusOK, out)
}

// target is one active membership of this workspace as a role change reads
// it, locked for the change.
type target struct{ owner, admin bool }

// lockTarget takes the workspace's role-assignment lock and reads the
// membership. A refusal for one that is not here, or is the owner's.
func lockTarget(ctx context.Context, tx pgx.Tx, workspaceID, memberID string) (target, error) {
	var t target
	if _, err := uuid.Parse(memberID); err != nil {
		return t, refusal{http.StatusNotFound, "no_such_member", "membership not found"}
	}
	if _, err := tx.Exec(ctx, adminSetLockSQL, workspaceID); err != nil {
		return t, err
	}
	err := tx.QueryRow(ctx, `
		SELECT `+holdsRootSQL+`, `+auth.HoldsAdminSQL+`
		  FROM workspace.members m WHERE m.id = $1::uuid AND m.workspace_id = $2 AND m.active`,
		memberID, workspaceID).Scan(&t.owner, &t.admin)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, refusal{http.StatusNotFound, "no_such_member", "membership not found"}
	}
	if err != nil {
		return t, err
	}
	if t.owner {
		return t, refusal{http.StatusForbidden, "owner", "the owner's role and membership are not changed here"}
	}
	return t, nil
}

// keepsAnAdmin refuses taking admin from memberID when no other active
// member holds it: a team must keep somebody who can run it.
func keepsAnAdmin(ctx context.Context, tx pgx.Tx, workspaceID, memberID string) error {
	var other bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspace.members m WHERE m.workspace_id = $1 AND m.active AND m.id <> $2::uuid AND `+auth.HoldsAdminSQL+`)`,
		workspaceID, memberID).Scan(&other); err != nil {
		return fmt.Errorf("count the administrators: %w", err)
	}
	if !other {
		return refusal{http.StatusConflict, "last_admin", "the workspace must keep at least one administrator"}
	}
	return nil
}

// HandleSetRole: PUT /members/{id}/role {"role":"admin"|"member"} →
// {"status":"updated"}.
func (h *Handlers) HandleSetRole(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	claims, _ := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	var req struct {
		Role string `json:"role"`
	}
	if httpx.DecodeLimited(r, &req, 1<<10) != nil || (req.Role != roleAdmin && req.Role != roleMember) {
		httpx.Error(w, http.StatusBadRequest, `role is "admin" or "member"`)
		return
	}
	err := h.inAccessChange(r, func(tx pgx.Tx) error {
		ctx := r.Context()
		t, err := lockTarget(ctx, tx, workspaceID, id)
		if err != nil {
			return err
		}
		if t.admin == (req.Role == roleAdmin) {
			return nil
		}
		before := roleMember
		if t.admin {
			before = roleAdmin
			if err := keepsAnAdmin(ctx, tx, workspaceID, id); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `
				DELETE FROM workspace.member_roles mr USING workspace.roles ro
				 WHERE mr.member_id = $1::uuid AND ro.id = mr.role_id AND ro.workspace_id = $2 AND ro.code = 'admin'`, id, workspaceID)
		} else {
			_, err = tx.Exec(ctx, `
				INSERT INTO workspace.member_roles (member_id, role_id)
				SELECT $1::uuid, ro.id FROM workspace.roles ro WHERE ro.workspace_id = $2 AND ro.code = 'admin' AND ro.active
				ON CONFLICT DO NOTHING`, id, workspaceID)
		}
		if err != nil {
			return fmt.Errorf("change the role: %w", err)
		}
		return writeAccessChange(ctx, tx, workspaceID, claims.UserID, "member.role", "member", id, before, req.Role)
	})
	if refused(w, err) {
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "failed to change the role")
		return
	}
	h.afterAccessChange(r, claims.UserID, "member.role", "member", id)
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

// HandleRemoveMember: DELETE /members/{id} → {"status":"removed"}. The
// membership is switched off and its roles dropped; the person's sessions in
// the workspace end, and their open invitations here are revoked so that one
// written earlier does not bring them back. Inviting them again does.
func (h *Handlers) HandleRemoveMember(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := nexus.WorkspaceID(r.Context())
	claims, _ := auth.UserFromContext(r.Context())
	id := chi.URLParam(r, "id")
	err := h.inAccessChange(r, func(tx pgx.Tx) error {
		ctx := r.Context()
		t, err := lockTarget(ctx, tx, workspaceID, id)
		if err != nil {
			return err
		}
		if t.admin {
			if err := keepsAnAdmin(ctx, tx, workspaceID, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM workspace.member_roles WHERE member_id = $1::uuid`, id); err != nil {
			return fmt.Errorf("drop the roles: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			WITH off AS (
			    UPDATE workspace.members SET active = FALSE, deactivated_at = now()
			     WHERE id = $1::uuid AND workspace_id = $2 RETURNING user_id
			)
			UPDATE workspace.sessions s SET revoked_at = now()
			  FROM off WHERE s.user_id = off.user_id AND s.workspace_id = $2 AND s.revoked_at IS NULL`,
			id, workspaceID); err != nil {
			return fmt.Errorf("switch the membership off: %w", err)
		}
		if _, err := tx.Exec(ctx, `SELECT workspace.revoke_member_invitations_of($1::uuid)`, id); err != nil {
			return fmt.Errorf("revoke the person's invitations: %w", err)
		}
		return writeAccessChange(ctx, tx, workspaceID, claims.UserID, "member.remove", "member", id, nil, nil)
	})
	if refused(w, err) {
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "failed to remove the member")
		return
	}
	h.afterAccessChange(r, claims.UserID, "member.remove", "member", id)
	httpx.JSON(w, http.StatusOK, map[string]string{"status": "removed"})
}
