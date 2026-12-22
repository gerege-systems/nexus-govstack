/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// TemporaryFor is how long a temporary conversation lives.
const TemporaryFor = 24 * time.Hour

// CodeNoShare is a share link that does not open: never made, or revoked.
const CodeNoShare = "no_such_share"

// Sweep deletes the temporary conversations whose time has passed, across
// every workspace (the platform path), and answers how many.
func Sweep(ctx context.Context, db nexus.DB) (int64, error) {
	tag, err := db.Exec(dbguard.OnPlatformPath(ctx),
		`DELETE FROM workspace.conversations WHERE expires_at IS NOT NULL AND expires_at <= now()`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// Shared is a share as its reader sees it: a snapshot of one branch.
type Shared struct {
	Title     string    `json:"title"`
	Messages  []Turn    `json:"messages"`
	CreatedAt time.Time `json:"created_at"`
}

// MarshalJSON names a Turn's fields for the reader.
func (t Turn) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Role string `json:"role"`
		Text string `json:"content"`
	}{t.Role, t.Text})
}

// UnmarshalJSON reads what MarshalJSON writes.
func (t *Turn) UnmarshalJSON(b []byte) error {
	var v struct {
		Role string `json:"role"`
		Text string `json:"content"`
	}
	err := json.Unmarshal(b, &v)
	t.Role, t.Text = v.Role, v.Text
	return err
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// HandleShare answers POST /conversations/{id}/share {message_id}: a new
// link to a snapshot of the branch that ends at message_id, replacing any
// earlier link. Only the token's hash is kept; the token is said once.
func (h *Handlers) HandleShare(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		MessageID string `json:"message_id"`
	}
	if err := httpx.DecodeLimited(r, &body, 4<<10); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "invalid request body")
		return
	}
	title, err := h.owns(r.Context(), id, workspaceID, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	if uuid.Validate(body.MessageID) != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "message_id is the last message to share")
		return
	}
	turns, err := h.shareable(r.Context(), id, body.MessageID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	if len(turns) == 0 {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoParent, "the message is not in this conversation")
		return
	}
	snapshot, err := json.Marshal(turns)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to share the conversation")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		httpx.ServerError(w, r, err, "failed to share the conversation")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `DELETE FROM workspace.conversation_shares WHERE conversation_id = $1 AND workspace_id = $2 AND user_id = $3`,
			id, workspaceID, userID); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(),
			`INSERT INTO workspace.conversation_shares (conversation_id, workspace_id, user_id, token_hash, title, messages)
			 VALUES ($1, $2, $3, $4, $5, $6)`, id, workspaceID, userID, hashToken(token), title, snapshot)
		return err
	})
	if err != nil {
		httpx.ServerError(w, r, err, "failed to share the conversation")
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]string{"token": token, "path": "/s#" + token})
}

// shareable is the branch ending at message, without the documents' text
// (attachments stay with their owner).
func (h *Handlers) shareable(ctx context.Context, conversation, message string) ([]Turn, error) {
	rows, err := h.db.Query(ctx,
		`WITH RECURSIVE up AS (
		     SELECT id, parent_id, role, content, 1 AS depth
		       FROM workspace.messages WHERE id = $1 AND conversation_id = $2
		     UNION ALL
		     SELECT m.id, m.parent_id, m.role, m.content, up.depth + 1
		       FROM workspace.messages m JOIN up ON m.id = up.parent_id AND m.conversation_id = $2
		      WHERE up.depth < $3)
		 SELECT role, content FROM up ORDER BY depth DESC`, message, conversation, readLimit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Turn, error) {
		var t Turn
		err := row.Scan(&t.Role, &t.Text)
		return t, err
	})
}

// HandleShareState answers GET /conversations/{id}/share: whether the
// conversation has a link now, and since when.
func (h *Handlers) HandleShareState(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var since time.Time
	err := h.db.QueryRow(r.Context(),
		`SELECT created_at FROM workspace.conversation_shares WHERE conversation_id = $1 AND workspace_id = $2 AND user_id = $3`,
		id, workspaceID, userID).Scan(&since)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.JSON(w, http.StatusOK, map[string]any{"shared": false})
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the share")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"shared": true, "created_at": since})
}

// HandleUnshare answers DELETE /conversations/{id}/share: the link stops
// opening at once.
func (h *Handlers) HandleUnshare(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, err := h.db.Exec(r.Context(),
		`DELETE FROM workspace.conversation_shares WHERE conversation_id = $1 AND workspace_id = $2 AND user_id = $3`,
		id, workspaceID, userID); err != nil {
		httpx.ServerError(w, r, err, "failed to revoke the share")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleShared answers POST /shares/open {token}: the snapshot, to any
// signed-in person holding the link. The token opens the conversation, so it
// travels in the body, and in the fragment of the link, never in a URL a
// server or a proxy logs. It is read on the platform path, by the token's
// hash alone, after the caller is known to be signed in.
func (h *Handlers) HandleShared(w http.ResponseWriter, r *http.Request) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil || claims.UserID == "" {
		httpx.Error(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "token is the share to open")
		return
	}
	if len(body.Token) < 40 || len(body.Token) > 64 {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoShare, "no such share")
		return
	}
	var out Shared
	var snapshot []byte
	err = h.db.QueryRow(dbguard.OnPlatformPath(r.Context()),
		`SELECT s.title, s.messages, s.created_at FROM workspace.conversation_shares s
		   JOIN workspace.conversations c ON c.id = s.conversation_id
		  WHERE s.token_hash = $1 AND (c.expires_at IS NULL OR c.expires_at > now())`, hashToken(body.Token)).Scan(&out.Title, &snapshot, &out.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoShare, "no such share")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the share")
		return
	}
	if err := json.Unmarshal(snapshot, &out.Messages); err != nil {
		httpx.ServerError(w, r, err, "failed to read the share")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
	httpx.JSON(w, http.StatusOK, out)
}
