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
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// WorkspacePromptKey is the workspace.ai_prompts key of what a workspace's
// administrators ask the assistant to keep in mind for everyone there
// (ai.CopilotService.systemPrompt reads it).
const WorkspacePromptKey = "workspace"

// MaxWorkspaceInstructions bounds a workspace's instructions.
const MaxWorkspaceInstructions = 6000

// CodeNotAdmin refuses a member who does not administer the workspace.
const CodeNotAdmin = "workspace_admin_required"

// MaxInstructions is member_instructions.content's width.
const MaxInstructions = 3000

// Instructions is what a member asks the assistant to keep in mind in this
// workspace: who they are, how they want to be answered.
type Instructions struct {
	Content string `json:"content"`
}

// HandleInstructions answers GET /me/instructions: the caller's own, in this
// workspace; empty when they wrote none.
func (h *Handlers) HandleInstructions(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	var out Instructions
	err := h.db.QueryRow(r.Context(),
		`SELECT content FROM workspace.member_instructions WHERE workspace_id = $1 AND user_id = $2`,
		workspaceID, userID).Scan(&out.Content)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpx.ServerError(w, r, err, "failed to read the instructions")
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// HandleSetInstructions answers PUT /me/instructions {content}: replaces the
// caller's own; empty removes them.
func (h *Handlers) HandleSetInstructions(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	var body Instructions
	if err := httpx.DecodeLimited(r, &body, 16<<10); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "invalid request body")
		return
	}
	content := strings.TrimSpace(body.Content)
	if utf8.RuneCountInString(content) > MaxInstructions {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "instructions are at most 3000 characters")
		return
	}
	var err error
	if content == "" {
		_, err = h.db.Exec(r.Context(),
			`DELETE FROM workspace.member_instructions WHERE workspace_id = $1 AND user_id = $2`, workspaceID, userID)
	} else {
		_, err = h.db.Exec(r.Context(),
			`INSERT INTO workspace.member_instructions (workspace_id, user_id, content) VALUES ($1, $2, $3)
			 ON CONFLICT (workspace_id, user_id) DO UPDATE SET content = EXCLUDED.content, updated_at = now()`,
			workspaceID, userID, content)
	}
	if err != nil {
		httpx.ServerError(w, r, err, "failed to keep the instructions")
		return
	}
	httpx.JSON(w, http.StatusOK, Instructions{Content: content})
}

// HandleWorkspaceInstructions answers GET /workspace/instructions: what the
// workspace's administrators asked the assistant to keep in mind there.
func (h *Handlers) HandleWorkspaceInstructions(w http.ResponseWriter, r *http.Request) {
	workspaceID, _, ok := caller(w, r)
	if !ok {
		return
	}
	var out Instructions
	err := h.db.QueryRow(r.Context(),
		`SELECT content FROM workspace.ai_prompts WHERE workspace_id = $1 AND prompt_key = $2 AND active
		  ORDER BY updated_at DESC LIMIT 1`, workspaceID, WorkspacePromptKey).Scan(&out.Content)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpx.ServerError(w, r, err, "failed to read the instructions")
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// HandleSetWorkspaceInstructions answers PUT /workspace/instructions {content}:
// the workspace's administrators replace them; empty removes them. They are
// this workspace's own row and never the deployment's shared prompts.
func (h *Handlers) HandleSetWorkspaceInstructions(w http.ResponseWriter, r *http.Request) {
	workspaceID, _, ok := caller(w, r)
	if !ok {
		return
	}
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil || !claims.IsAdmin || claims.WorkspaceID != workspaceID {
		httpx.ErrorCode(w, http.StatusForbidden, CodeNotAdmin, "only the workspace's administrators set its instructions")
		return
	}
	var body Instructions
	if err := httpx.DecodeLimited(r, &body, 32<<10); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "invalid request body")
		return
	}
	content := strings.TrimSpace(body.Content)
	if utf8.RuneCountInString(content) > MaxWorkspaceInstructions {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "instructions are at most 6000 characters")
		return
	}
	err = pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(),
			`DELETE FROM workspace.ai_prompts WHERE workspace_id = $1 AND prompt_key = $2`, workspaceID, WorkspacePromptKey); err != nil {
			return err
		}
		if content == "" {
			return nil
		}
		_, err := tx.Exec(r.Context(),
			`INSERT INTO workspace.ai_prompts (workspace_id, prompt_key, content) VALUES ($1, $2, $3)`,
			workspaceID, WorkspacePromptKey, content)
		return err
	})
	if err != nil {
		httpx.ServerError(w, r, err, "failed to keep the instructions")
		return
	}
	httpx.JSON(w, http.StatusOK, Instructions{Content: content})
}
