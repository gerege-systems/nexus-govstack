/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/accounts"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// A team's invitation is an offer to the person whose verified e-mail
// address it names, theirs to accept or decline (accounts/invitations.go).

// HandlePendingInvitations: GET /me/invitations →
// {"invitations":[{"id","workspace_id","workspace","role","invited_by","expires_at"}]}.
func (h *Handlers) HandlePendingInvitations(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	invitations, err := h.accounts.PendingInvitations(r.Context(), claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to load the invitations")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"invitations": invitations})
}

// HandleAnswerInvitation: POST /me/invitations/{id} {"accept": true|false}
// → {"status":"accepted"|"declined"}. 404 for an invitation that is not the
// caller's to answer; 409 when the workspace cannot take them in now.
func (h *Handlers) HandleAnswerInvitation(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.RequireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Accept *bool `json:"accept"`
	}
	if httpx.DecodeLimited(r, &req, 1<<10) != nil || req.Accept == nil {
		httpx.Error(w, http.StatusBadRequest, `"accept" is required`)
		return
	}
	err := h.accounts.AnswerInvitation(r.Context(), claims.UserID, chi.URLParam(r, "id"), *req.Accept)
	switch {
	case errors.Is(err, accounts.ErrNoSuchInvitation):
		httpx.Error(w, http.StatusNotFound, "no such invitation")
		return
	case errors.Is(err, accounts.ErrInvitationNotAccepted):
		httpx.Error(w, http.StatusConflict, "the workspace cannot take you in now")
		return
	case err != nil:
		httpx.ServerError(w, r, err, "failed to answer the invitation")
		return
	}
	status := "declined"
	if *req.Accept {
		status = "accepted"
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"status": status})
}
