/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

// The caller's own ways in that are open right now: the browser sessions they
// hold and the devices kept signed in by a grant (device_grant.go), and ending
// one of them by name. /auth/logout-all ends every one at once; this is for the
// one machine somebody recognises in the list and no longer has.
//
// Every query runs on the platform path, keyed by the user id the caller
// resolved from their own session — the same authority revokeForUser uses —
// and a row of anybody else's answers exactly as a row that does not exist.
// No digest of a session or of a refresh token ever leaves this file.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/audit"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// OwnSession is one open session of the caller's, as the list shows it.
type OwnSession struct {
	ID         string    `json:"id"`
	AuthMethod string    `json:"auth_method"`
	UserAgent  string    `json:"user_agent"`
	IPAddress  string    `json:"ip_address"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	// WorkspaceName is the workspace the session acts in; "" for none.
	WorkspaceName string `json:"workspace_name"`
	// Current is the session this request came with.
	Current bool `json:"current"`
}

// ListForUser is the person's open sessions, newest first — open as Resolve
// reads it: not revoked, not expired and, with an idle timeout, not idle past it.
// currentTokenHash marks the caller's own.
func (s *SessionStore) ListForUser(ctx context.Context, userID, currentTokenHash string) ([]OwnSession, error) {
	var idleTimeout any
	if idle := s.idleTimeout(); idle > 0 {
		idleTimeout = idle.String()
	}
	rows, err := s.db.Query(nexus.WithoutWorkspace(ctx),
		`SELECT s.id::text, s.auth_method, s.user_agent, s.ip_address,
		        s.created_at, s.last_seen_at, s.expires_at, COALESCE(t.name, ''),
		        s.token_hash = $2
		   FROM workspace.sessions s
		   LEFT JOIN registry.workspaces t ON t.id = s.workspace_id
		  WHERE s.user_id = $1::uuid AND s.revoked_at IS NULL AND s.expires_at > NOW()
		    AND ($3::interval IS NULL OR s.last_seen_at > NOW() - $3::interval)
		  ORDER BY s.last_seen_at DESC, s.created_at DESC`,
		userID, currentTokenHash, idleTimeout)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	list := []OwnSession{}
	for rows.Next() {
		var o OwnSession
		if err := rows.Scan(&o.ID, &o.AuthMethod, &o.UserAgent, &o.IPAddress,
			&o.CreatedAt, &o.LastSeenAt, &o.ExpiresAt, &o.WorkspaceName, &o.Current); err != nil {
			return nil, fmt.Errorf("list sessions: %w", err)
		}
		list = append(list, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return list, nil
}

// HandleOwnSessions lists the caller's open sessions and signed-in devices.
func (h *Handlers) HandleOwnSessions(w http.ResponseWriter, r *http.Request) {
	claims, ok := RequireUser(w, r)
	if !ok {
		return
	}
	sessions, err := h.sessions.ListForUser(r.Context(), claims.UserID, HashSessionToken(TokenFromRequest(r)))
	if err != nil {
		httpx.ServerError(w, r, err, "could not read the sessions")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

// HandleRevokeOwnSession ends one of the caller's sessions by id. Ending the
// one this request came with is signing out: its cookie is cleared too.
func (h *Handlers) HandleRevokeOwnSession(w http.ResponseWriter, r *http.Request) {
	claims, ok := RequireUser(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	ctx := nexus.WithoutWorkspace(r.Context())
	// The revocation and its audit row in one transaction, the row last.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.ServerError(w, r, err, "could not end the session")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// id::text, so an id that is not a uuid is a session that does not exist
	// rather than a database error.
	var current bool
	err = tx.QueryRow(ctx,
		`UPDATE workspace.sessions SET revoked_at = NOW()
		  WHERE id::text = $1 AND user_id = $2::uuid AND revoked_at IS NULL AND expires_at > NOW()
		 RETURNING token_hash = $3`,
		id, claims.UserID, HashSessionToken(TokenFromRequest(r))).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "no such session")
		return
	}
	if err != nil {
		httpx.ServerError(w, r, err, "could not end the session")
		return
	}
	if err := audit.RecordTx(ctx, tx, claims.WorkspaceID, claims.UserID, "auth.session_revoked", "session",
		map[string]any{"session_id": id, "current": current}); err != nil {
		httpx.ServerError(w, r, err, "could not end the session")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.ServerError(w, r, err, "could not end the session")
		return
	}
	if current {
		ClearSessionCookie(w)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"status": "revoked", "current": current})
}
