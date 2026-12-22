/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat

import (
	"net/http"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// maxNote is message_feedback.note's width.
const maxNote = 1000

// HandleFeedback answers PUT /conversations/{id}/messages/{message}/feedback
// {rating: 1 | -1 | 0, note}: the person's thumbs on one of the assistant's
// answers in their own conversation. 0 takes the rating back. 204 on success,
// 404 for an answer that is not theirs or not the assistant's.
func (h *Handlers) HandleFeedback(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	message, ok := pathID(w, r, "message")
	if !ok {
		return
	}
	var body struct {
		Rating int    `json:"rating"`
		Note   string `json:"note"`
	}
	if err := httpx.DecodeLimited(r, &body, 4<<10); err != nil || body.Rating < -1 || body.Rating > 1 {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "rating is 1, -1 or 0")
		return
	}
	note := strings.TrimSpace(body.Note)
	if len([]rune(note)) > maxNote {
		note = string([]rune(note)[:maxNote])
	}
	var found bool
	if err := h.db.QueryRow(r.Context(),
		`SELECT EXISTS (SELECT 1 FROM workspace.messages
		   WHERE id = $1 AND conversation_id = $2 AND workspace_id = $3 AND user_id = $4 AND role = 'assistant')`,
		message, id, workspaceID, userID).Scan(&found); err != nil {
		httpx.ServerError(w, r, err, "failed to read the answer")
		return
	}
	if !found {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoParent, "no such answer")
		return
	}
	var err error
	if body.Rating == 0 {
		_, err = h.db.Exec(r.Context(), `DELETE FROM workspace.message_feedback WHERE message_id = $1`, message)
	} else {
		_, err = h.db.Exec(r.Context(),
			`INSERT INTO workspace.message_feedback (message_id, workspace_id, user_id, rating, note)
			 VALUES ($1, $2, $3, $4, $5)
			 ON CONFLICT (message_id) DO UPDATE SET rating = EXCLUDED.rating, note = EXCLUDED.note, updated_at = NOW()`,
			message, workspaceID, userID, body.Rating, note)
	}
	if err != nil {
		httpx.ServerError(w, r, err, "failed to keep the rating")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
