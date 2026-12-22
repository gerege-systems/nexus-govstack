/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/live"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// me is the root of the signed-in person's own routes.
const me = "/api/v1/me"

// deletionSignInWindow is how recently somebody must have signed in to schedule
// the deletion of their account or of a workspace they founded — the
// window the platform's other step-ups use (nexus.RequireFreshSignIn).
const deletionSignInWindow = 10 * time.Minute

// Routes mounts what a person asks for on their own behalf.
//
// The gate is handed in rather than imported, and that is the whole reason this
// package can sit beside the workspace plane instead of inside it. Resolving a
// session is the workspace plane's work — it owns the table, the cookie and the
// rules about suspension — and importing it here would bring every query in
// that package with it, each one written for somebody acting inside an
// workspace. So the host, which is the one file allowed to name more than
// one of these trees, passes the middleware in. See internal/server/server.go.
func (s *Store) Routes(r chi.Router, gate func(http.Handler) http.Handler) {
	// The person's own tree, /api/v1/me/…, by full path in a group rather than
	// mounted with Route: a mount would claim every /api/v1/me/… address, and
	// the platform's /api/v1 group answers other parts of /me (the account,
	// its sign-in methods, its apps) on the same router. Registered side by
	// side, chi finds each route in whichever tree holds it.
	r.Group(func(mr chi.Router) {
		mr.Use(gate)
		mr.Post(me+"/workspaces", s.HandleCreateTeam)
		mr.Get(me+"/workspaces/owned", s.HandleFounded)
		mr.Post(me+"/workspaces/{id}/leave", s.HandleLeave)
		// Scheduling a deletion asks for a fresh sign-in: an old cookie must
		// not be enough to end an account or a workspace. Taking one back
		// (DELETE) protects, so it is never slowed down.
		fresh := nexus.RequireFreshSignIn(deletionSignInWindow)
		mr.With(fresh).Post(me+"/workspaces/{id}/deletion", s.HandleWorkspaceDeletion)
		mr.Delete(me+"/workspaces/{id}/deletion", s.HandleWorkspaceDeletion)
		mr.With(fresh).Post(me+"/deletion", s.HandleAccountDeletion)
		mr.Get(me+"/notifications", s.HandleNotifications)
		mr.Get(me+"/received", s.HandleReceivedList)
		mr.Get(me+"/received/{id}", s.HandleReceived)
		mr.Delete(me+"/received/{id}", s.HandleReceived)
		mr.Get(me+"/skills", s.HandleSkills)
		mr.Post(me+"/skills", s.HandleSkills)
		mr.Post(me+"/skills/{id}", s.HandleSkill)
		mr.Get(me+"/connectors", s.HandleConnectors)
		mr.Post(me+"/connectors", s.HandleConnectors)
		mr.Post(me+"/connectors/callback", s.HandleConnectCallback)
		mr.Post(me+"/connectors/{id}/connect", s.HandleConnect)
		mr.Patch(me+"/connectors/{id}", s.HandleConnector)
		mr.Delete(me+"/connectors/{id}", s.HandleConnector)
		mr.Patch(me+"/skills/{id}", s.HandleSkill)
		mr.Delete(me+"/skills/{id}", s.HandleSkill)
		// What changed, as it does: a Server-Sent Events stream of topics to read again (platform/live).
		mr.Get(me+"/live", live.Default.Handler(func(r *http.Request) (string, bool) {
			claims, err := nexus.UserFromContext(r.Context())
			return claims.UserID, err == nil && claims.UserID != ""
		}))
		mr.Get(me+"/notifications/unread-count", s.HandleUnreadCount)
		mr.Post(me+"/notifications/read-all", s.HandleMarkRead)
		mr.Post(me+"/notifications/{id}/read", s.HandleMarkRead)
		mr.Get(me+"/notifications/email-mutes", s.HandleEmailMutes)
		mr.Get(me+"/notifications/email-kinds", s.HandleEmailKinds)
		mr.Put(me+"/notifications/email-mutes/{kind}", s.HandleEmailMute)
		mr.Delete(me+"/notifications/email-mutes/{kind}", s.HandleEmailMute)
	})
}

// HandleCreateTeam opens a team with the caller as its owner.
func (s *Store) HandleCreateTeam(w http.ResponseWriter, r *http.Request) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil {
		httpx.Error(w, http.StatusBadRequest, "malformed request body")
		return
	}
	id, err := s.CreateTeam(r.Context(), claims.UserID, body.Name)
	switch {
	case err == nil:
		httpx.JSON(w, http.StatusCreated, map[string]any{"workspace_id": id, "workspace_name": strings.TrimSpace(body.Name)})
	case errors.Is(err, ErrBadTeamName):
		httpx.ErrorCode(w, http.StatusBadRequest, "team_name_invalid", "a team name of 1 to 100 characters is required")
	default:
		slog.Error("person: could not create a team", "error", err, "user_id", claims.UserID)
		httpx.Error(w, http.StatusInternalServerError, "could not create the team")
	}
}

// HandleFounded lists the workspaces this person founded, with their
// deletion state.
func (s *Store) HandleFounded(w http.ResponseWriter, r *http.Request) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	orgs, err := s.FoundedWorkspaces(r.Context(), claims.UserID)
	if err != nil {
		slog.Error("person: could not list founded workspaces", "error", err, "user_id", claims.UserID)
		httpx.Error(w, http.StatusInternalServerError, "could not list your workspaces")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"workspaces": orgs})
}

// HandleWorkspaceDeletion schedules (POST) or takes back (DELETE) the
// deletion of a workspace this person founded.
func (s *Store) HandleWorkspaceDeletion(w http.ResponseWriter, r *http.Request) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	workspaceID := chi.URLParam(r, "id")
	var due time.Time
	if r.Method == http.MethodDelete {
		err = s.RestoreWorkspace(r.Context(), claims.UserID, workspaceID)
	} else {
		due, err = s.DeleteWorkspace(r.Context(), claims.UserID, workspaceID)
	}
	switch {
	case err == nil && r.Method == http.MethodDelete:
		httpx.JSON(w, http.StatusOK, map[string]any{"restored": true})
	case err == nil:
		slog.Warn("person: a founder scheduled their workspace's deletion",
			"user_id", claims.UserID, "workspace_id", workspaceID, "due", due)
		httpx.JSON(w, http.StatusOK, map[string]any{"deletion_scheduled_at": due})
	case errors.Is(err, ErrNotFounder):
		httpx.ErrorCode(w, http.StatusForbidden, "not_founder", err.Error())
	case errors.Is(err, ErrAlreadyScheduled):
		httpx.ErrorCode(w, http.StatusConflict, "already_scheduled", err.Error())
	default:
		slog.Error("person: could not change a workspace's deletion", "error", err,
			"user_id", claims.UserID, "workspace_id", workspaceID)
		httpx.Error(w, http.StatusInternalServerError, "could not change the deletion")
	}
}

// HandleLeave: POST /me/workspaces/{id}/leave → 204. The person leaves a
// team they belong to; their sessions in it end, so the screen moves to
// another workspace first.
func (s *Store) HandleLeave(w http.ResponseWriter, r *http.Request) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	err = s.LeaveWorkspace(r.Context(), claims.UserID, chi.URLParam(r, "id"))
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrNotTeamMember):
		httpx.ErrorCode(w, http.StatusNotFound, "not_member", ErrNotTeamMember.Error())
	case errors.Is(err, ErrOwnerStays):
		httpx.ErrorCode(w, http.StatusConflict, "owner", ErrOwnerStays.Error())
	case errors.Is(err, ErrLastAdmin):
		httpx.ErrorCode(w, http.StatusConflict, "last_admin", ErrLastAdmin.Error())
	default:
		httpx.ServerError(w, r, err, "could not leave the team")
	}
}

// HandleAccountDeletion schedules this person's own account for deletion.
// Every session ends with it, this one included.
func (s *Store) HandleAccountDeletion(w http.ResponseWriter, r *http.Request) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	due, err := s.DeleteAccount(r.Context(), claims.UserID)
	var sole *SoleAdminError
	switch {
	case err == nil:
		slog.Warn("person: an account was scheduled for deletion by its owner",
			"user_id", claims.UserID, "due", due)
		httpx.JSON(w, http.StatusOK, map[string]any{"deletion_scheduled_at": due})
	case errors.As(err, &sole):
		httpx.ErrorCode(w, http.StatusConflict, "sole_admin", sole.Error())
	default:
		slog.Error("person: could not schedule an account deletion", "error", err, "user_id", claims.UserID)
		httpx.Error(w, http.StatusInternalServerError, "could not delete the account")
	}
}
