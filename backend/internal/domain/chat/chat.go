/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package chat keeps a member's conversations with the assistant.
 *
 * A conversation belongs to the person who started it, in the workspace it was
 * started in (workspace.conversations, policy owner_isolation): not to the
 * workspace's administrators, and not to the same person in another workspace.
 * When they leave the workspace their conversations there go with the
 * membership, because nobody else could ever read them.
 *
 * Messages form a tree (parent_id), the way LibreChat keeps them: sending again
 * from an earlier message, or asking for another answer, adds a sibling branch
 * instead of rewriting what was said. What the assistant is sent is the path
 * from the new message back to the root, never the browser's own account of
 * the conversation.
 */

package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

const (
	maxTitle   = 200
	maxText    = 100000
	listLimit  = 100
	readLimit  = 2000
	maxHistory = 40
	// titleRunes is how much of the first question names a new conversation.
	titleRunes = 80
)

// Stable codes a client words in its own language.
const (
	CodeInvalid      = "invalid_request"
	CodeNotFound     = "no_such_conversation"
	CodeNoParent     = "no_such_message"
	CodeNotAQuestion = "not_a_question"
)

// Root is the parent_id of a question that starts a new tree beside the
// conversation's first one: how its first question is edited.
const Root = "00000000-0000-0000-0000-000000000000"

// Turn is one step of the history the assistant is sent.
type Turn struct {
	Role string // "user" or "assistant"
	Text string
	// Tools are the tools an answer was made with. A step too old for its text
	// to be sent is still there for them, with no Text.
	Tools []string
}

// Ask is what the assistant is asked: the new text, the path that led to it,
// and, when the person said yes to a change it proposed, that confirmation as
// the assistant sent it.
type Ask struct {
	Prompt  string
	History []Turn
	Confirm json.RawMessage
	// Model is the "provider:model" the person picked; empty is the default.
	Model string
	// Pictures are the question's attached pictures; its documents are
	// already in Prompt.
	Pictures []Picture
}

// Picture is an attached picture as the assistant is shown it: Data is base64.
type Picture struct {
	Mime string
	Data string
}

// Reply is the assistant's answer. Confirm is a change it proposes and has not
// made; it is passed to the client and not kept, since it expires.
type Reply struct {
	Text     string
	Tools    []string
	Degraded bool
	Confirm  json.RawMessage
	// Model is the "provider:model" that answered, kept with the answer.
	Model string
	// Widgets are the connectors' interfaces for the person, kept with it.
	Widgets []Widget
}

// Widget is an interface a connector returned with an answer (MCP-UI): HTML
// the shell draws in its sandboxed artifact frame, never the model's to read.
type Widget struct {
	Connector string `json:"connector"`
	URI       string `json:"uri"`
	HTML      string `json:"html"`
}

// Progress is one piece of an answer on its way: Text written, or Tool used.
type Progress struct {
	Text string
	Tool string
}

// Assistant answers a turn. progress, when not nil, is told the answer as it
// is written. Failure turns a failed answer into the status, stable code and
// sentence the client is given, in the assistant's own vocabulary
// (internal/domain/ai), and never the provider's words.
type Assistant interface {
	Answer(r *http.Request, ask Ask, progress func(Progress)) (Reply, error)
	Failure(ctx context.Context, err error) (status int, code, message string)
}

// Titler is an Assistant that can also name a conversation from its first
// question and answer. Without it, or when it fails, the question's own first
// words stay the title.
type Titler interface {
	Title(ctx context.Context, question, answer string) (string, error)
}

// Conversation is one conversation; Messages is filled when one is read.
type Conversation struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Pinned    bool      `json:"pinned"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Archived is kept out of the list until asked for (?archived=true).
	Archived bool `json:"archived,omitempty"`
	// ExpiresAt marks a temporary conversation: unlisted, and deleted by
	// Sweep once it has passed.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Messages  []Message  `json:"messages,omitempty"`
}

// Message is one message of the tree.
type Message struct {
	ID        string    `json:"id"`
	ParentID  *string   `json:"parent_id"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	Tools     []string  `json:"tools"`
	Degraded  bool      `json:"degraded,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// Model is the "provider:model" that wrote an answer.
	Model string `json:"model,omitempty"`
	// Files are a question's attachments.
	Files []Attachment `json:"files,omitempty"`
	// Rating is the person's thumbs on an answer: 1 up, -1 down, absent unrated.
	Rating int `json:"rating,omitempty"`
	// Widgets are an answer's connector interfaces (Reply.Widgets).
	Widgets []Widget `json:"widgets,omitempty"`
}

// Handlers serves /api/v1/conversations.
type Handlers struct {
	db        nexus.DB
	assistant Assistant
	live      Live
	following followers
}

// New builds the handlers over the workspace plane's pool. live may be nil:
// then an answer is seen only by the request that asked for it.
func New(db nexus.DB, assistant Assistant, live Live) *Handlers {
	return &Handlers{db: db, assistant: assistant, live: live}
}

// Routes mounts the conversations. Reading and arranging one's own
// conversations needs only a session; asking the assistant needs what
// /ai/chat needs (internal/domain/ai), behind the same limits.
func (h *Handlers) Routes(r chi.Router, permissions nexus.PermissionStore) {
	ask := r.With(nexus.RequirePermission(permissions, "ai.read"), nexus.RateLimit(20, 10), nexus.QuotaGate("ai"))
	r.Route("/conversations", func(cr chi.Router) {
		cr.Get("/", h.HandleList)
		cr.Post("/", h.HandleCreate)
		cr.Post("/search", h.HandleSearch)
		cr.Get("/{id}", h.HandleRead)
		cr.Get("/{id}/live", h.HandleLive)
		cr.Patch("/{id}", h.HandleUpdate)
		cr.Delete("/{id}", h.HandleDelete)
	})
	ask.Post("/conversations/{id}/messages", h.HandleSend)
	ask.Post("/conversations/{id}/messages/{message}/answers", h.HandleRegenerate)
	r.Put("/conversations/{id}/messages/{message}/feedback", h.HandleFeedback)
	r.Get("/conversations/{id}/files/{file}", h.HandleFile)
	r.Post("/conversations/{id}/share", h.HandleShare)
	r.Get("/conversations/{id}/share", h.HandleShareState)
	r.Delete("/conversations/{id}/share", h.HandleUnshare)
	r.Post("/shares/open", h.HandleShared)
	r.Get("/me/prompts", h.HandlePrompts)
	r.Post("/me/prompts", h.HandleCreatePrompt)
	r.Put("/me/prompts/{id}", h.HandleUpdatePrompt)
	r.Delete("/me/prompts/{id}", h.HandleDeletePrompt)
	r.Get("/me/instructions", h.HandleInstructions)
	r.Put("/me/instructions", h.HandleSetInstructions)
	r.Get("/workspace/instructions", h.HandleWorkspaceInstructions)
	r.Put("/workspace/instructions", h.HandleSetWorkspaceInstructions)
}

// caller is who is asking, in which workspace.
func caller(w http.ResponseWriter, r *http.Request) (workspaceID, userID string, ok bool) {
	workspaceID, ok = nexus.RequireWorkspace(w, r)
	if !ok {
		return "", "", false
	}
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil || claims.UserID == "" {
		httpx.Error(w, http.StatusUnauthorized, "authentication required")
		return "", "", false
	}
	return workspaceID, claims.UserID, true
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	id := chi.URLParam(r, name)
	if uuid.Validate(id) != nil {
		code := CodeNotFound
		if name == "message" {
			code = CodeNoParent
		}
		httpx.ErrorCode(w, http.StatusNotFound, code, "not found")
		return "", false
	}
	return id, true
}

// cleanTitle is a title as kept: trimmed, one line, at most maxTitle runes.
func cleanTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxTitle {
		s = string([]rune(s)[:maxTitle])
	}
	return s
}

// titleFrom names a conversation after its first question.
func titleFrom(text string) string {
	t := cleanTitle(text)
	if utf8.RuneCountInString(t) > titleRunes {
		t = strings.TrimSpace(string([]rune(t)[:titleRunes])) + "…"
	}
	return t
}

// escapeLike makes s match itself in an ILIKE pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

const conversationColumns = `id::text, title, pinned, created_at, updated_at, archived, expires_at`

// HandleList answers GET /conversations?archived=: the caller's conversations
// in this workspace, pinned first, newest first. archived=true lists the
// archived ones instead. A temporary conversation is never listed.
func (h *Handlers) HandleList(w http.ResponseWriter, r *http.Request) {
	h.list(w, r, "", r.URL.Query().Get("archived") == "true")
}

// HandleSearch answers POST /conversations/search {q, archived?}: HandleList's
// answer, only where q matches a title or anything said in the conversation.
// What somebody looks for among their own conversations is personal, so it is
// in the body and not in a URL.
func (h *Handlers) HandleSearch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Q        string `json:"q"`
		Archived bool   `json:"archived"`
	}
	if err := httpx.DecodeLimited(r, &body, 4<<10); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "q is what to search for")
		return
	}
	h.list(w, r, strings.TrimSpace(body.Q), body.Archived)
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request, q string, archived bool) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	if utf8.RuneCountInString(q) > maxTitle {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "the search is too long")
		return
	}
	rows, err := h.db.Query(r.Context(),
		`SELECT `+conversationColumns+` FROM workspace.conversations c
		  WHERE c.workspace_id = $1 AND c.user_id = $2 AND c.archived = $6 AND c.expires_at IS NULL
		    AND ($3 = '' OR c.title ILIKE '%' || $4 || '%' OR EXISTS (
		         SELECT 1 FROM workspace.messages m
		          WHERE m.conversation_id = c.id AND m.workspace_id = c.workspace_id AND m.user_id = c.user_id
		            AND m.search @@ plainto_tsquery('simple', $3)))
		  ORDER BY c.pinned DESC, c.updated_at DESC LIMIT $5`,
		workspaceID, userID, q, escapeLike(q), listLimit, archived)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversations")
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[conversationRow])
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversations")
		return
	}
	out := make([]Conversation, len(list))
	for i, c := range list {
		out[i] = Conversation(c)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"conversations": out})
}

// conversationRow is a Conversation as one row reads it.
type conversationRow struct {
	ID        string
	Title     string
	Pinned    bool
	CreatedAt time.Time
	UpdatedAt time.Time
	Archived  bool
	ExpiresAt *time.Time
	Messages  []Message `db:"-"`
}

// HandleCreate answers POST /conversations {title?}.
func (h *Handlers) HandleCreate(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	var body struct {
		Title     string `json:"title"`
		Temporary bool   `json:"temporary"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeLimited(r, &body, 4<<10); err != nil {
			httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "invalid request body")
			return
		}
	}
	c, err := h.create(r.Context(), workspaceID, userID, cleanTitle(body.Title), body.Temporary)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to start the conversation")
		return
	}
	httpx.JSON(w, http.StatusCreated, c)
}

func (h *Handlers) create(ctx context.Context, workspaceID, userID, title string, temporary bool) (Conversation, error) {
	var c conversationRow
	err := h.db.QueryRow(ctx,
		`INSERT INTO workspace.conversations (workspace_id, user_id, title, expires_at)
		 VALUES ($1, $2, $3, CASE WHEN $4 THEN now() + make_interval(secs => $5) END)
		 RETURNING `+conversationColumns, workspaceID, userID, title, temporary, TemporaryFor.Seconds()).
		Scan(&c.ID, &c.Title, &c.Pinned, &c.CreatedAt, &c.UpdatedAt, &c.Archived, &c.ExpiresAt)
	return Conversation(c), err
}

// HandleRead answers GET /conversations/{id}: the conversation with every
// message of its tree, oldest first.
func (h *Handlers) HandleRead(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var c Conversation
	err := h.db.QueryRow(r.Context(),
		`SELECT `+conversationColumns+` FROM workspace.conversations
		  WHERE id = $1 AND workspace_id = $2 AND user_id = $3 AND (expires_at IS NULL OR expires_at > now())`, id, workspaceID, userID).
		Scan(&c.ID, &c.Title, &c.Pinned, &c.CreatedAt, &c.UpdatedAt, &c.Archived, &c.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	rows, err := h.db.Query(r.Context(),
		`SELECT `+messageColumns+`,
		        COALESCE((SELECT f.rating FROM workspace.message_feedback f WHERE f.message_id = messages.id), 0)
		   FROM workspace.messages
		  WHERE conversation_id = $1 AND workspace_id = $2 AND user_id = $3
		  ORDER BY created_at, id LIMIT $4`, id, workspaceID, userID, readLimit)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	c.Messages, err = pgx.CollectRows(rows, scanRatedMessage)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	if c.Messages == nil {
		c.Messages = []Message{}
	}
	files, err := h.attachments(r.Context(), id, workspaceID, userID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	for i := range c.Messages {
		c.Messages[i].Files = files[c.Messages[i].ID]
	}
	httpx.JSON(w, http.StatusOK, c)
}

// HandleUpdate answers PATCH /conversations/{id} {title?, pinned?}.
func (h *Handlers) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Title    *string `json:"title"`
		Pinned   *bool   `json:"pinned"`
		Archived *bool   `json:"archived"`
	}
	if err := httpx.DecodeLimited(r, &body, 4<<10); err != nil || (body.Title == nil && body.Pinned == nil && body.Archived == nil) {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "nothing to change")
		return
	}
	var title *string
	if body.Title != nil {
		t := cleanTitle(*body.Title)
		title = &t
	}
	var c Conversation
	err := h.db.QueryRow(r.Context(),
		`UPDATE workspace.conversations
		    SET title = coalesce($4, title), pinned = coalesce($5, pinned), archived = coalesce($6, archived)
		  WHERE id = $1 AND workspace_id = $2 AND user_id = $3
		 RETURNING `+conversationColumns, id, workspaceID, userID, title, body.Pinned, body.Archived).
		Scan(&c.ID, &c.Title, &c.Pinned, &c.CreatedAt, &c.UpdatedAt, &c.Archived, &c.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to change the conversation")
		return
	}
	httpx.JSON(w, http.StatusOK, c)
}

// HandleDelete answers DELETE /conversations/{id}: the conversation and every
// message in it are gone, not hidden.
func (h *Handlers) HandleDelete(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	tag, err := h.db.Exec(r.Context(),
		`DELETE FROM workspace.conversations WHERE id = $1 AND workspace_id = $2 AND user_id = $3`,
		id, workspaceID, userID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to delete the conversation")
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
