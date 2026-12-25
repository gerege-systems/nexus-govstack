/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Closing a team workspace and opening it again: the administrator's answer
 * to abuse. Suspending revokes every session standing in the workspace in the
 * same transaction, so the people already in it are stopped at once; the
 * suspension cache (auth.WorkspaceSuspended) stops the next request.
 */

package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/audit"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
)

// Refusals particular to workspaces.
const (
	CodeNoSuchWorkspace = "no_such_workspace"
	CodeNotATeam        = "not_a_team"
	CodeRootWorkspace   = "root_workspace"
	CodeBeingDeleted    = "scheduled_for_deletion"
	CodeReasonRequired  = "reason_required"
)

// maxSuspensionReason bounds what members are shown when they are refused.
const maxSuspensionReason = 500

// foundersDeletion is the reason registry.schedule_workspace_deletion writes on
// a team that was open: closed by its founder's deletion, and by nobody else.
const foundersDeletion = "deleted by its founder"

// listLimit is how many rows a search answers with: enough to find one, not
// a way to page through the deployment.
const listLimit = 50

// Workspace is one workspace as the administration lists it.
type Workspace struct {
	ID          string     `json:"id"`
	Slug        string     `json:"slug"`
	Name        string     `json:"name"`
	Type        string     `json:"type"`
	Root        bool       `json:"root"`
	Members     int        `json:"members"`
	SuspendedAt *time.Time `json:"suspended_at"`
	Reason      string     `json:"suspension_reason"`
	Deleting    bool       `json:"scheduled_for_deletion"`
}

// HandleListWorkspaces: GET /api/v1/admin/workspaces[?q=] → {"workspaces":[…]},
// team workspaces whose name or slug contains q, newest first.
func (h *Handlers) HandleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	rows, err := h.db.Query(dbguard.OnPlatformPath(r.Context()),
		`SELECT t.id::text, t.slug, t.name, t.type, t.root,
		        (SELECT count(*)::int FROM workspace.members m WHERE m.workspace_id = t.id AND m.active),
		        t.suspended_at, t.suspension_reason, t.deletion_scheduled_at IS NOT NULL
		   FROM registry.workspaces t
		  WHERE t.type = 'team'
		    AND ($1 = '' OR strpos(lower(t.name), lower($1)) > 0 OR strpos(t.slug, lower($1)) > 0)
		  ORDER BY t.created_at DESC, t.id
		  LIMIT $2`, strings.TrimSpace(r.URL.Query().Get("q")), listLimit)
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the workspaces")
		return
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Workspace])
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the workspaces")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"workspaces": found})
}

// errRefused carries a refusal decided inside a transaction out to the
// handler, which answers it.
type errRefused struct {
	status        int
	code, message string
}

func (e errRefused) Error() string { return e.message }

// answer writes err: a refusal as itself, anything else as a 500.
func answer(w http.ResponseWriter, r *http.Request, err error, failure string) {
	var refusal errRefused
	if errors.As(err, &refusal) {
		httpx.ErrorCode(w, refusal.status, refusal.code, refusal.message)
		return
	}
	httpx.ServerError(w, r, err, failure)
}

// lockTeam reads the workspace for update and refuses what may not be
// suspended or resumed. suspended is an administrator's suspension; a team
// closed only because its founder is deleting it is deleting and not suspended.
func lockTeam(ctx context.Context, tx pgx.Tx, id string) (suspended, deleting bool, err error) {
	var kind string
	var root bool
	err = tx.QueryRow(ctx,
		`SELECT type, root,
		        suspended_at IS NOT NULL AND (deletion_scheduled_at IS NULL OR suspension_reason NOT IN ('', $2)),
		        deletion_scheduled_at IS NOT NULL
		   FROM registry.workspaces WHERE id::text = $1 FOR UPDATE`, id, foundersDeletion).
		Scan(&kind, &root, &suspended, &deleting)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, false, errRefused{http.StatusNotFound, CodeNoSuchWorkspace, "no such workspace"}
	case err != nil:
		return false, false, err
	case kind != "team":
		// A personal workspace is one person's: lock the account instead.
		return false, false, errRefused{http.StatusConflict, CodeNotATeam, "only a team workspace is suspended; lock the account instead"}
	case root:
		return false, false, errRefused{http.StatusConflict, CodeRootWorkspace, "the deployment's own workspace cannot be suspended"}
	}
	return suspended, deleting, nil
}

// HandleSuspendWorkspace: POST /api/v1/admin/workspaces/{id}/suspension
// {"reason"} → 204. Idempotent; no fresh sign-in, because it protects. A team
// its founder is deleting can be suspended too: the founder may take the
// deletion back, and must not reopen it by that.
func (h *Handlers) HandleSuspendWorkspace(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if httpx.DecodeLimited(r, &req, 1<<12) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	// The members are shown it: an empty one tells them nothing.
	if req.Reason == "" || len(req.Reason) > maxSuspensionReason {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeReasonRequired, "say why, in a few words the members will see")
		return
	}
	id := chi.URLParam(r, "id")
	ctx := dbguard.OnPlatformPath(r.Context())
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		suspended, _, err := lockTeam(ctx, tx, id)
		if err != nil || suspended {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE registry.workspaces SET suspended_at = NOW(), suspension_reason = $2 WHERE id::text = $1`,
			id, req.Reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE workspace.sessions SET revoked_at = NOW()
			  WHERE workspace_id::text = $1 AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM workspace.oauth2_authorization_codes
			  WHERE workspace_id::text = $1 AND consumed_at IS NULL`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE workspace.oauth2_tokens SET revoked_at = NOW()
			  WHERE workspace_id::text = $1 AND revoked_at IS NULL`, id); err != nil {
			return err
		}
		return audit.RecordTx(ctx, tx, audit.NoWorkspace, claims.UserID, "admin.workspace.suspended", id,
			map[string]any{"reason": req.Reason})
	})
	if err != nil {
		answer(w, r, err, "could not suspend the workspace")
		return
	}
	h.forget(id)
	w.WriteHeader(http.StatusNoContent)
}

// HandleResumeWorkspace: DELETE /api/v1/admin/workspaces/{id}/suspension → 204.
// Not for a workspace closed only by its founder's deletion: resuming it here
// would cancel the deletion by the back door. One that is suspended as well
// loses the suspension and stays closed, the founder's to restore.
func (h *Handlers) HandleResumeWorkspace(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	ctx := dbguard.OnPlatformPath(r.Context())
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		suspended, deleting, err := lockTeam(ctx, tx, id)
		if err != nil {
			return err
		}
		if !suspended {
			if deleting {
				return errRefused{http.StatusConflict, CodeBeingDeleted, "this workspace is being deleted by its founder"}
			}
			return nil
		}
		if _, err := tx.Exec(ctx,
			`UPDATE registry.workspaces
			    SET suspended_at = CASE WHEN deletion_scheduled_at IS NOT NULL THEN suspended_at END,
			        suspension_reason = CASE WHEN deletion_scheduled_at IS NOT NULL THEN $2 ELSE '' END
			  WHERE id::text = $1`, id, foundersDeletion); err != nil {
			return err
		}
		return audit.RecordTx(ctx, tx, audit.NoWorkspace, claims.UserID, "admin.workspace.resumed", id, nil)
	})
	if err != nil {
		answer(w, r, err, "could not resume the workspace")
		return
	}
	h.forget(id)
	w.WriteHeader(http.StatusNoContent)
}
