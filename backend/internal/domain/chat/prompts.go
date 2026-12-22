/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

const (
	// MaxPromptName and MaxPromptBody are workspace.prompts' widths.
	MaxPromptName = 80
	MaxPromptBody = 6000
	// MaxPrompts is how many prompts one member keeps in a workspace.
	MaxPrompts = 200
	// CodeTooMany refuses a prompt past MaxPrompts.
	CodeTooMany = "too_many_prompts"
)

// Prompt is a saved prompt: what a member types often, offered in the
// composer by "/" and its name.
type Prompt struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updated_at"`
}

// promptInput is what a POST or PATCH names; it is checked by valid.
type promptInput struct {
	Name string `json:"name"`
	Body string `json:"body"`
}

func (p *promptInput) valid() bool {
	p.Name, p.Body = strings.TrimSpace(p.Name), strings.TrimSpace(p.Body)
	return p.Name != "" && p.Body != "" &&
		utf8.RuneCountInString(p.Name) <= MaxPromptName && utf8.RuneCountInString(p.Body) <= MaxPromptBody
}

const promptColumns = `id::text, name, body, updated_at`

func scanPrompt(row pgx.CollectableRow) (Prompt, error) {
	var p Prompt
	return p, row.Scan(&p.ID, &p.Name, &p.Body, &p.UpdatedAt)
}

// HandlePrompts answers GET /me/prompts: the caller's own in this workspace,
// by name.
func (h *Handlers) HandlePrompts(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	rows, err := h.db.Query(r.Context(),
		`SELECT `+promptColumns+` FROM workspace.prompts WHERE workspace_id = $1 AND user_id = $2 ORDER BY lower(name), id LIMIT $3`,
		workspaceID, userID, MaxPrompts)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the prompts")
		return
	}
	prompts, err := pgx.CollectRows(rows, scanPrompt)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the prompts")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"prompts": prompts})
}

// HandleCreatePrompt answers POST /me/prompts {name, body}.
func (h *Handlers) HandleCreatePrompt(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	var body promptInput
	if err := httpx.DecodeLimited(r, &body, 32<<10); err != nil || !body.valid() {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "a prompt needs a name (at most 80 characters) and a text (at most 6000)")
		return
	}
	// The count and the insert are one statement, so two at once cannot pass
	// the bound together by much; the bound is a courtesy, not a quota.
	row := h.db.QueryRow(r.Context(),
		`INSERT INTO workspace.prompts (workspace_id, user_id, name, body)
		 SELECT $1, $2, $3, $4 WHERE (SELECT count(*) FROM workspace.prompts WHERE workspace_id = $1 AND user_id = $2) < $5
		 RETURNING `+promptColumns, workspaceID, userID, body.Name, body.Body, MaxPrompts)
	var p Prompt
	err := row.Scan(&p.ID, &p.Name, &p.Body, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusConflict, CodeTooMany, "at most 200 prompts")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to keep the prompt")
		return
	}
	httpx.JSON(w, http.StatusCreated, p)
}

// HandleUpdatePrompt answers PUT /me/prompts/{id} {name, body}.
func (h *Handlers) HandleUpdatePrompt(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var body promptInput
	if err := httpx.DecodeLimited(r, &body, 32<<10); err != nil || !body.valid() {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "a prompt needs a name (at most 80 characters) and a text (at most 6000)")
		return
	}
	var p Prompt
	err := h.db.QueryRow(r.Context(),
		`UPDATE workspace.prompts SET name = $4, body = $5, updated_at = now()
		  WHERE id = $1 AND workspace_id = $2 AND user_id = $3 RETURNING `+promptColumns,
		id, workspaceID, userID, body.Name, body.Body).Scan(&p.ID, &p.Name, &p.Body, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to keep the prompt")
		return
	}
	httpx.JSON(w, http.StatusOK, p)
}

// HandleDeletePrompt answers DELETE /me/prompts/{id}.
func (h *Handlers) HandleDeletePrompt(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	tag, err := h.db.Exec(r.Context(),
		`DELETE FROM workspace.prompts WHERE id = $1 AND workspace_id = $2 AND user_id = $3`, id, workspaceID, userID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to delete the prompt")
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
