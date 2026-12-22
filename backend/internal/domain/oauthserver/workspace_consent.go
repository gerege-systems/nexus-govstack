/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// A workspace administrator may consent to an application for every member
// (Entra's "admin consent"): the members are then not asked for what it
// covers. It is kept apart from each person's own grant (oauth2_consents) and
// only ever read beside it, never merged into it — so taking it back takes
// back exactly what it gave, and a person's own grant survives it.

// WorkspaceConsent is one application the workspace let in for everybody.
type WorkspaceConsent struct {
	ClientID  string    `json:"client_id"`
	Name      string    `json:"name"`
	Scopes    []Scope   `json:"scopes"`
	GrantedAt time.Time `json:"granted_at"`
}

// workspaceScopes returns what the workspace granted a client, nil for nothing.
func (s *Store) workspaceScopes(ctx context.Context, workspaceID, clientID string) ([]string, error) {
	var scopes []string
	err := s.db.QueryRow(ctx,
		`SELECT scopes FROM workspace.oauth2_workspace_consents WHERE workspace_id = $1 AND client_id = $2`,
		workspaceID, clientID).Scan(&scopes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return scopes, err
}

// Granted is what stands for a person and a client in a workspace: their own
// grant (personal, what a new approval widens) and, with the workspace's,
// everything they are covered for (effective, what a decision reads).
func (s *Store) Granted(ctx context.Context, workspaceID, userID, clientID string) (personal, effective []string, err error) {
	personal, err = s.GetConsent(ctx, workspaceID, userID, clientID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, nil, err
	}
	shared, err := s.workspaceScopes(ctx, workspaceID, clientID)
	if err != nil {
		return nil, nil, fmt.Errorf("read the workspace's consent: %w", err)
	}
	return personal, union(personal, shared), nil
}

// WorkspaceConsents lists what the workspace let in for everybody, newest first.
func (s *Store) WorkspaceConsents(ctx context.Context, workspaceID string) ([]WorkspaceConsent, error) {
	rows, err := s.db.Query(ctx, `
		SELECT wc.client_id, c.client_name, wc.scopes, wc.granted_at
		  FROM workspace.oauth2_workspace_consents wc
		  JOIN workspace.oauth2_clients c ON c.client_id = wc.client_id
		 WHERE wc.workspace_id = $1
		 ORDER BY wc.granted_at DESC
		 LIMIT $2`, workspaceID, maxListedGrants)
	if err != nil {
		return nil, fmt.Errorf("list the workspace's consents: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (WorkspaceConsent, error) {
		var c WorkspaceConsent
		var names []string
		if err := row.Scan(&c.ClientID, &c.Name, &names, &c.GrantedAt); err != nil {
			return c, err
		}
		c.Scopes = describe(names)
		return c, nil
	})
}

// ConsentForWorkspace records (or replaces) the workspace's consent.
func (s *Store) ConsentForWorkspace(ctx context.Context, workspaceID, clientID, by string, scopes []string) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO workspace.oauth2_workspace_consents (workspace_id, client_id, scopes, granted_by)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (workspace_id, client_id)
		DO UPDATE SET scopes = EXCLUDED.scopes, granted_by = EXCLUDED.granted_by, granted_at = NOW()`,
		workspaceID, clientID, scopes, by)
	if err != nil {
		return fmt.Errorf("record the workspace's consent: %w", err)
	}
	return nil
}

// WithdrawForWorkspace takes the workspace's consent back, and every live token
// the client holds in this workspace with it: tokens do not say which consent
// they were issued under, and a member with a grant of their own is only asked
// to sign in again. ErrNotFound when there was nothing to take back.
func (s *Store) WithdrawForWorkspace(ctx context.Context, workspaceID, clientID string) error {
	var withdrawn int
	err := s.db.QueryRow(ctx, `
		WITH withdrawn AS (
			DELETE FROM workspace.oauth2_workspace_consents
			 WHERE workspace_id = $1 AND client_id = $2
			RETURNING client_id
		), revoked AS (
			UPDATE workspace.oauth2_tokens SET revoked_at = NOW()
			 WHERE workspace_id = $1 AND client_id = $2 AND revoked_at IS NULL
			   AND EXISTS (SELECT 1 FROM withdrawn)
		)
		SELECT count(*) FROM withdrawn`, workspaceID, clientID).Scan(&withdrawn)
	if err != nil {
		return fmt.Errorf("withdraw the workspace's consent: %w", err)
	}
	if withdrawn == 0 {
		return ErrNotFound
	}
	return nil
}

// describe turns scope names into what a person reads, dropping unknown ones.
func describe(names []string) []Scope {
	out := make([]Scope, 0, len(names))
	for _, name := range names {
		if scope, found := LookupScope(name); found {
			out = append(out, scope)
		}
	}
	return out
}

// AdminRoutes are the workspace administrator's consents, behind admin (the
// workspace-administrator gate the composition root hands over).
func (s *SSOProvider) AdminRoutes(r chi.Router, admin func(http.Handler) http.Handler) {
	r.With(admin).Get("/workspace/consents", s.HandleWorkspaceConsents)
	// Letting an app in for every member asks for a recent sign-in, as the
	// deployment's own administration does; taking it back does not.
	r.With(admin, nexus.RequireFreshSignIn(10*time.Minute)).Put("/workspace/consents/{client}", s.HandleConsentForWorkspace)
	r.With(admin).Delete("/workspace/consents/{client}", s.HandleWithdrawForWorkspace)
}

// HandleWorkspaceConsents is GET /api/v1/workspace/consents.
func (s *SSOProvider) HandleWorkspaceConsents(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.currentUser(r)
	if !ok {
		httpx.Error(w, http.StatusUnauthorized, "sign in first")
		return
	}
	list, err := s.store.WorkspaceConsents(r.Context(), claims.WorkspaceID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not list the workspace's consents")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"consents": list})
}

// HandleConsentForWorkspace is PUT /api/v1/workspace/consents/{client}
// {"scopes": [...]}: the administrator lets an application in for everybody.
// Only an application this workspace may use, and only scopes it registered.
func (s *SSOProvider) HandleConsentForWorkspace(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.currentUser(r)
	if !ok {
		httpx.Error(w, http.StatusUnauthorized, "sign in first")
		return
	}
	var req struct {
		Scopes []string `json:"scopes"`
	}
	if httpx.DecodeLimited(r, &req, 1<<12) != nil || len(req.Scopes) == 0 {
		httpx.ErrorCode(w, http.StatusBadRequest, "invalid_request", "name the scopes to allow")
		return
	}
	id := chi.URLParam(r, "client")
	client, err := s.store.GetClient(r.Context(), id)
	if err != nil || client == nil || client.Disabled || !s.allowedForWorkspace(r.Context(), claims.WorkspaceID, claims.UserID, id) {
		httpx.ErrorCode(w, http.StatusNotFound, "no_such_application", "no such application")
		return
	}
	scopes := slices.Clone(req.Scopes)
	slices.Sort(scopes)
	scopes = slices.Compact(scopes)
	for _, scope := range scopes {
		if !slices.Contains(client.Scopes, scope) {
			httpx.ErrorCode(w, http.StatusBadRequest, "invalid_scope", "the application did not register that scope")
			return
		}
	}
	if err := s.store.ConsentForWorkspace(r.Context(), claims.WorkspaceID, id, claims.UserID, scopes); err != nil {
		httpx.ServerError(w, r, err, "could not record the consent")
		return
	}
	record(r.Context(), claims.WorkspaceID, "oauth2.workspace_consent_granted", map[string]any{"client_id": id, "scopes": scopes})
	w.WriteHeader(http.StatusNoContent)
}

// HandleWithdrawForWorkspace is DELETE /api/v1/workspace/consents/{client}.
func (s *SSOProvider) HandleWithdrawForWorkspace(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.currentUser(r)
	if !ok {
		httpx.Error(w, http.StatusUnauthorized, "sign in first")
		return
	}
	id := chi.URLParam(r, "client")
	err := s.store.WithdrawForWorkspace(r.Context(), claims.WorkspaceID, id)
	if errors.Is(err, ErrNotFound) {
		httpx.ErrorCode(w, http.StatusNotFound, "no_such_application", "no such application")
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "could not take the consent back")
		return
	}
	record(r.Context(), claims.WorkspaceID, "oauth2.workspace_consent_withdrawn", map[string]any{"client_id": id})
	w.WriteHeader(http.StatusNoContent)
}
