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
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// Grant is one application the person let in, in the workspace they are in:
// what the "Connected apps" screen lists and the person can take back.
type Grant struct {
	ClientID  string    `json:"client_id"`
	Name      string    `json:"name"`
	ClientURI string    `json:"client_uri,omitempty"`
	LogoURI   string    `json:"logo_uri,omitempty"`
	Scopes    []Scope   `json:"scopes"`
	GrantedAt time.Time `json:"granted_at"`
}

// maxListedGrants bounds the list; nobody lets in more applications than this.
const maxListedGrants = 200

// Grants lists the person's own grants in a workspace, newest first.
func (s *Store) Grants(ctx context.Context, workspaceID, userID string) ([]Grant, error) {
	rows, err := s.db.Query(ctx, `
		SELECT oc.client_id, c.client_name, c.client_uri, c.logo_uri, oc.scopes, oc.granted_at
		  FROM workspace.oauth2_consents oc
		  JOIN workspace.oauth2_clients c ON c.client_id = oc.client_id
		 WHERE oc.workspace_id = $1 AND oc.user_id = $2
		 ORDER BY oc.granted_at DESC
		 LIMIT $3`, workspaceID, userID, maxListedGrants)
	if err != nil {
		return nil, fmt.Errorf("list grants: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Grant, error) {
		var g Grant
		var names []string
		if err := row.Scan(&g.ClientID, &g.Name, &g.ClientURI, &g.LogoURI, &names, &g.GrantedAt); err != nil {
			return g, err
		}
		g.Scopes = describe(names)
		return g, nil
	})
}

// Withdraw takes back the person's own grant to a client in a workspace, and
// every token the client holds in their name there, in one statement: an
// application that loses its consent must not keep a refresh token that
// outlives it. ErrNotFound when there was nothing to take back.
func (s *Store) Withdraw(ctx context.Context, workspaceID, userID, clientID string) error {
	var withdrawn int
	err := s.db.QueryRow(ctx, `
		WITH withdrawn AS (
			DELETE FROM workspace.oauth2_consents
			 WHERE workspace_id = $1 AND user_id = $2 AND client_id = $3
			RETURNING client_id
		), revoked AS (
			UPDATE workspace.oauth2_tokens SET revoked_at = NOW()
			 WHERE workspace_id = $1 AND user_id = $2 AND client_id = $3 AND revoked_at IS NULL
			   AND EXISTS (SELECT 1 FROM withdrawn)
		)
		SELECT count(*) FROM withdrawn`, workspaceID, userID, clientID).Scan(&withdrawn)
	if err != nil {
		return fmt.Errorf("withdraw a grant: %w", err)
	}
	if withdrawn == 0 {
		return ErrNotFound
	}
	return nil
}

// HandleGrants is GET /api/v1/oauth2/grants: the applications the person let
// in, in the workspace they are signed into.
func (s *SSOProvider) HandleGrants(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.currentUser(r)
	if !ok {
		httpx.Error(w, http.StatusUnauthorized, "sign in first")
		return
	}
	grants, err := s.store.Grants(r.Context(), claims.WorkspaceID, claims.UserID)
	if err != nil {
		httpx.ServerError(w, r, err, "could not list the applications")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"grants": grants})
}

// HandleWithdraw is DELETE /api/v1/oauth2/grants/{client}: the person takes an
// application's access back. It is theirs to do, so a support session may not.
func (s *SSOProvider) HandleWithdraw(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.currentUser(r)
	if !ok {
		httpx.Error(w, http.StatusUnauthorized, "sign in first")
		return
	}
	client := chi.URLParam(r, "client")
	err := s.store.Withdraw(r.Context(), claims.WorkspaceID, claims.UserID, client)
	if errors.Is(err, ErrNotFound) {
		httpx.Error(w, http.StatusNotFound, "no such application")
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "could not take the access back")
		return
	}
	slog.InfoContext(r.Context(), "a person withdrew an application's access", "client_id", client)
	record(r.Context(), claims.WorkspaceID, "oauth2.consent_withdrawn", map[string]any{"client_id": client})
	w.WriteHeader(http.StatusNoContent)
}
