/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// HandleWorkspaces answers which workspaces the caller may act for.
//
// A user with one membership gets a list of one. That is not a wasted answer:
// it is what lets the client show where it is without claiming there is
// somewhere else to go.
func (h *Handlers) HandleWorkspaces(w http.ResponseWriter, r *http.Request) {
	claims, ok := RequireUser(w, r)
	if !ok {
		return
	}

	options, err := h.sessions.WorkspacesForUser(nexus.WithoutWorkspace(r.Context()), claims.UserID)
	if err != nil {
		slog.Error("failed to list the workspaces a user belongs to", "user_id", claims.UserID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "failed to list workspaces")
		return
	}

	httpx.JSON(w, http.StatusOK, map[string]any{
		"current":    claims.WorkspaceID,
		"workspaces": options,
		// Which of them this session is reading across. Empty would be
		// ambiguous on the client — "none" and "just the current one" look the
		// same — so the acting workspace is always named.
		"active": activeOrCurrent(claims),
	})
}

func activeOrCurrent(claims UserClaims) []string {
	if len(claims.AllowedWorkspaceIDs) > 0 {
		return claims.AllowedWorkspaceIDs
	}
	return []string{claims.WorkspaceID}
}

// HandleSetActiveWorkspaces chooses which workspaces this session reads across.
//
// Not mounted: POST /auth/workspaces/active was folded into POST /auth/workspace
// (docs/NAMING.md), which is HandleSwitchWorkspace.
//
// The list is a request, not an instruction: every id is held against an active
// membership and the ones that do not survive are dropped rather than refused,
// so a tab left open since before somebody changed jobs narrows quietly instead
// of failing. The workspace being acted in is always kept.
func (h *Handlers) HandleSetActiveWorkspaces(w http.ResponseWriter, r *http.Request) {
	var body struct {
		WorkspaceIDs []string `json:"workspace_ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, "malformed request body")
		return
	}
	// A group with this many workspaces in it is not what this feature is
	// for, and an unbounded array becomes an unbounded query parameter.
	if len(body.WorkspaceIDs) > 64 {
		httpx.Error(w, http.StatusBadRequest, "too many workspaces")
		return
	}

	token := TokenFromRequest(r)
	if token == "" {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	active, err := h.sessions.SetActiveWorkspaces(r.Context(), token, body.WorkspaceIDs)
	if err != nil {
		if errors.Is(err, ErrSessionInvalid) {
			httpx.Error(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		slog.Error("could not set the active workspaces", "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not save the selection")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"active": active})
}

// HandleSwitchWorkspace moves the caller's session to another of their workspaces.
//
// Until this existed, which workspace a person acted in was decided once, at
// login, by whichever membership was oldest — someone who works for two
// workspaces could reach only one of them, and the only way to change that
// was to edit the database. Signing out and back in would not have helped: the
// login picks the same oldest membership every time, deliberately.
func (h *Handlers) HandleSwitchWorkspace(w http.ResponseWriter, r *http.Request) {
	claims, ok := RequireUser(w, r)
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxLoginBody)
	var req struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if decodeErr := json.NewDecoder(r.Body).Decode(&req); decodeErr != nil || strings.TrimSpace(req.WorkspaceID) == "" {
		httpx.Error(w, http.StatusBadRequest, "workspace_id is required")
		return
	}
	req.WorkspaceID = strings.TrimSpace(req.WorkspaceID)

	// Already there. Answering rather than rotating keeps a double-click on the
	// workspace you are in from replacing a working session with another one.
	if req.WorkspaceID == claims.WorkspaceID {
		httpx.JSON(w, http.StatusOK, map[string]any{"workspace_id": claims.WorkspaceID, "switched": false})
		return
	}

	token, expiresAt, err := h.sessions.SwitchWorkspace(nexus.WithoutWorkspace(r.Context()), TokenFromRequest(r), req.WorkspaceID)
	switch {
	case errors.Is(err, ErrNotAMember):
		// Not 404: whether that workspace exists is not this caller's business.
		httpx.Error(w, http.StatusForbidden, "no membership in that workspace")
		return
	case errors.Is(err, ErrSessionInvalid):
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	case err != nil:
		slog.Error("failed to switch workspace", "user_id", claims.UserID, "workspace_id", req.WorkspaceID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "failed to switch workspace")
		return
	}

	SetSessionCookie(w, token, expiresAt)
	// Recorded against the workspace being left, because that is the trail an
	// administrator of it reads: this person stopped acting here, and when.
	audit.Record(r.Context(), claims.WorkspaceID, claims.UserID, "auth.tenant_switched", "session",
		map[string]any{"from": claims.WorkspaceID, "to": req.WorkspaceID})
	httpx.JSON(w, http.StatusOK, map[string]any{
		"workspace_id": req.WorkspaceID,
		"switched":     true,
		"expires_at":   expiresAt,
	})
}
