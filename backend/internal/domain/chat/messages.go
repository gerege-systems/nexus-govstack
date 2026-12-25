/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
)

const messageColumns = `id::text, parent_id::text, role, content, tools, degraded, created_at, model, widgets`

// scanRatedMessage is scanMessage for a read that adds the person's rating.
func scanRatedMessage(row pgx.CollectableRow) (Message, error) {
	var m Message
	var tools, widgets []byte
	if err := row.Scan(&m.ID, &m.ParentID, &m.Role, &m.Content, &tools, &m.Degraded, &m.CreatedAt, &m.Model, &widgets, &m.Rating); err != nil {
		return m, err
	}
	if err := json.Unmarshal(tools, &m.Tools); err != nil {
		return m, err
	}
	return m, json.Unmarshal(widgets, &m.Widgets)
}

// MaxSendBody is the largest question a send accepts: room for MaxFiles
// pictures, base64, beside the text. The server raises its body ceiling to
// it for this route alone (server.requestBodyLimit).
const MaxSendBody = 1<<20 + MaxFiles*MaxImage*4/3

// turn is one question on its way to an answer: whose conversation, which
// question (kept already, or the one being answered again), what is asked.
type turn struct {
	conversation, workspace, user, title string
	question                             *Message
	follows                              string
	ask                                  Ask
}

// Streams reports whether the client asked to read the answer as it is
// written (Accept: text/event-stream).
func streams(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

// respond asks the assistant and keeps its answer, said all at once as JSON,
// or as it is written when the client streams:
//
//	event: question  {question, title}  — the kept question (not on .../answers)
//	event: delta     {text}             — the answer, piece by piece
//	event: tool      {tool}             — a tool the assistant used
//	event: answer    {answer, title, confirm?} — the answer as kept; it replaces the pieces
//	event: error     {code, message}    — the answer failed; the question is kept
//
// The answer is kept whether or not the client is still there to read it.
func (h *Handlers) respond(w http.ResponseWriter, r *http.Request, t turn) {
	follows := t.follows
	if t.question != nil {
		follows = t.question.ID
	}
	keepCtx := context.WithoutCancel(r.Context())
	if !streams(r) {
		reply, err := h.assistant.Answer(r, t.ask, nil)
		if err != nil {
			status, code, message := h.assistant.Failure(r.Context(), err)
			httpx.ErrorCode(w, status, code, message)
			return
		}
		answer, err := h.keep(keepCtx, t.conversation, t.workspace, t.user, &follows, "assistant", reply.Text, reply.Tools, reply.Degraded, reply.Model, "", nil, reply.Widgets)
		if err != nil {
			httpx.ServerError(w, r, err, "failed to keep the answer")
			return
		}
		t.title = h.name(keepCtx, t, reply.Text)
		httpx.JSON(w, http.StatusCreated, exchange{Question: t.question, Answer: answer, Title: t.title, Confirm: reply.Confirm})
		return
	}

	rc := http.NewResponseController(w)
	// Open for as long as the answer takes, not the server's write deadline.
	_ = rc.SetWriteDeadline(time.Time{})
	head := w.Header()
	head.Set("Content-Type", "text/event-stream")
	head.Set("Cache-Control", "no-cache, no-transform")
	head.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	var tape Tape
	if h.live != nil {
		tape = h.live.Record(keepCtx, t.conversation)
		defer tape.End()
	}
	send := func(event string, v any) {
		data, err := json.Marshal(v)
		if err != nil {
			return
		}
		if tape != nil && event != "question" {
			tape.Put(event, data)
		}
		// A client that has gone is not an error: the answer is still kept.
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		_ = rc.Flush()
	}
	if t.question != nil {
		send("question", map[string]any{"question": t.question, "title": t.title})
	}
	reply, err := h.assistant.Answer(r, t.ask, func(p Progress) {
		switch {
		case p.Text != "":
			send("delta", map[string]string{"text": p.Text})
		case p.Tool != "":
			send("tool", map[string]string{"tool": p.Tool})
		}
	})
	if err != nil {
		_, code, message := h.assistant.Failure(r.Context(), err)
		send("error", map[string]string{"code": code, "message": message})
		return
	}
	answer, err := h.keep(keepCtx, t.conversation, t.workspace, t.user, &follows, "assistant", reply.Text, reply.Tools, reply.Degraded, reply.Model, "", nil, reply.Widgets)
	if err != nil {
		slog.ErrorContext(r.Context(), "chat: could not keep an answer", "error", err)
		send("error", map[string]string{"code": "not_kept", "message": "the answer could not be kept"})
		return
	}
	t.title = h.name(keepCtx, t, reply.Text)
	send("answer", exchange{Answer: answer, Title: t.title, Confirm: reply.Confirm})
}

// name gives a new conversation a title the model writes, once: after the
// first answer to its first question, and only while the title is still the
// one taken from that question. It answers the title the conversation has.
func (h *Handlers) name(ctx context.Context, t turn, answer string) string {
	titler, ok := h.assistant.(Titler)
	if !ok || t.question == nil || t.question.ParentID != nil || t.title != titleFrom(t.question.Content) || answer == "" {
		return t.title
	}
	named, err := titler.Title(ctx, t.question.Content, answer)
	if err != nil {
		slog.InfoContext(ctx, "chat: the model did not name the conversation", "error", err)
		return t.title
	}
	named = titleFrom(strings.Trim(strings.TrimSpace(named), `"'«»“”.`))
	if named == "" {
		return t.title
	}
	if _, err := h.db.Exec(ctx,
		`UPDATE workspace.conversations SET title = $1 WHERE id = $2 AND workspace_id = $3 AND user_id = $4 AND title = $5`,
		named, t.conversation, t.workspace, t.user, t.title); err != nil {
		slog.WarnContext(ctx, "chat: could not keep the conversation's title", "error", err)
		return t.title
	}
	return named
}

// exchange is what one send answers: the question as kept and the answer as
// kept, and a change the assistant proposes, when it does.
type exchange struct {
	Question *Message        `json:"question,omitempty"`
	Answer   Message         `json:"answer"`
	Title    string          `json:"title"`
	Confirm  json.RawMessage `json:"confirm,omitempty"`
}

// owns reports whether the conversation is the caller's, in this workspace.
func (h *Handlers) owns(ctx context.Context, id, workspaceID, userID string) (title string, err error) {
	err = h.db.QueryRow(ctx,
		`SELECT title FROM workspace.conversations
		  WHERE id = $1 AND workspace_id = $2 AND user_id = $3 AND (expires_at IS NULL OR expires_at > now())`,
		id, workspaceID, userID).Scan(&title)
	return title, err
}

// path is the branch that ends at message id, root first: what the assistant
// is sent. Only the last maxHistory steps carry their text; of the ones before,
// only an answer that used tools is there, because which services a
// conversation has read from does not wear off (ai.heardBefore).
func (h *Handlers) path(ctx context.Context, conversationID, id string) ([]Turn, error) {
	rows, err := h.db.Query(ctx,
		`WITH RECURSIVE up AS (
		     SELECT id, parent_id, role, content::text, tools, 1 AS depth
		       FROM workspace.messages WHERE id = $1 AND conversation_id = $2
		     UNION ALL
		     SELECT m.id, m.parent_id, m.role, CASE WHEN up.depth < $3 THEN m.content::text ELSE '' END, m.tools, up.depth + 1
		       FROM workspace.messages m JOIN up ON m.id = up.parent_id AND m.conversation_id = $2
		      WHERE up.depth < $4)
		 SELECT role, content || COALESCE((
		          SELECT string_agg(E'\n\n<file name="' || replace(f.name, '"', '''') || E'">\n' || convert_from(f.data, 'UTF8') || E'\n</file>', '' ORDER BY f.created_at, f.id)
		            FROM workspace.message_files f WHERE f.message_id = up.id AND f.mime NOT LIKE 'image/%' AND up.depth <= $3), ''), tools
		   FROM up WHERE depth <= $3 OR tools <> '[]' ORDER BY depth DESC`, id, conversationID, maxHistory, readLimit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Turn, error) {
		var t Turn
		err := row.Scan(&t.Role, &t.Text, &t.Tools)
		return t, err
	})
}

// HandleSend answers POST /conversations/{id}/messages {text, parent_id?,
// confirm?}. The question is kept before the assistant is asked, so a failed
// answer loses nothing: the client asks again with .../answers.
//
// parent_id is the message the question follows; without it the question
// follows the newest message, or starts the tree, and Root starts a new tree
// beside the first. Sending from an earlier message is how a question is
// edited: a new branch, the old one kept.
func (h *Handlers) HandleSend(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Text     string          `json:"text"`
		ParentID *string         `json:"parent_id"`
		Confirm  json.RawMessage `json:"confirm"`
		Model    string          `json:"model"`
		Files    []Upload        `json:"files"`
	}
	if err := httpx.DecodeLimited(r, &body, MaxSendBody); err != nil {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "invalid request body")
		return
	}
	text := strings.TrimSpace(body.Text)
	if (text == "" && len(body.Confirm) == 0 && len(body.Files) == 0) || utf8.RuneCountInString(text) > maxText {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeInvalid, "a message needs text")
		return
	}
	files, err := accept(body.Files)
	var refused errFile
	if errors.As(err, &refused) {
		httpx.ErrorCode(w, http.StatusBadRequest, CodeBadFile, refused.Error())
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the files")
		return
	}
	// Received is answered: what follows runs to its end even if the person
	// leaves, and is there when they come back.
	ctx := context.WithoutCancel(r.Context())
	title, err := h.owns(ctx, id, workspaceID, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}

	var parent *string
	switch {
	case body.ParentID != nil && *body.ParentID == Root:
		// A new root: the first question asked again, beside the first.
	case body.ParentID != nil:
		if uuid.Validate(*body.ParentID) != nil {
			httpx.ErrorCode(w, http.StatusNotFound, CodeNoParent, "the message to follow is not in this conversation")
			return
		}
		parent = body.ParentID
	default:
		var newest string
		err := h.db.QueryRow(ctx,
			`SELECT id::text FROM workspace.messages WHERE conversation_id = $1 AND workspace_id = $2 AND user_id = $3
			  ORDER BY created_at DESC, id DESC LIMIT 1`, id, workspaceID, userID).Scan(&newest)
		if err == nil {
			parent = &newest
		} else if !errors.Is(err, pgx.ErrNoRows) {
			httpx.ServerError(w, r, err, "failed to read the conversation")
			return
		}
	}
	var history []Turn
	if parent != nil {
		if history, err = h.path(ctx, id, *parent); err != nil {
			httpx.ServerError(w, r, err, "failed to read the conversation")
			return
		}
		if len(history) == 0 {
			httpx.ErrorCode(w, http.StatusNotFound, CodeNoParent, "the message to follow is not in this conversation")
			return
		}
	}

	if title == "" && text != "" {
		title = titleFrom(text)
	} else if title == "" && len(files) > 0 {
		title = titleFrom(files[0].Name)
	}
	question, err := h.keep(ctx, id, workspaceID, userID, parent, "user", text, nil, false, "", title, files, nil)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to keep the message")
		return
	}
	h.respond(w, r, turn{conversation: id, workspace: workspaceID, user: userID, title: title, question: &question,
		ask: Ask{Prompt: withDocuments(text, files), History: history, Confirm: body.Confirm, Model: body.Model, Pictures: pictures(files)}})
}

// HandleRegenerate answers POST /conversations/{id}/messages/{message}/answers:
// another answer to a question already kept, beside any answer it has. It is
// also how a question whose answer failed is asked again. ?model= asks another
// of the offered models (ai.Models) than the one that answered before.
func (h *Handlers) HandleRegenerate(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := caller(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	messageID, ok := pathID(w, r, "message")
	if !ok {
		return
	}
	// Received is answered: what follows runs to its end even if the person
	// leaves, and is there when they come back.
	ctx := context.WithoutCancel(r.Context())
	title, err := h.owns(ctx, id, workspaceID, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	history, err := h.path(ctx, id, messageID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	if len(history) == 0 {
		httpx.ErrorCode(w, http.StatusNotFound, CodeNoParent, "no such message in this conversation")
		return
	}
	last := history[len(history)-1]
	if last.Role != "user" {
		httpx.ErrorCode(w, http.StatusConflict, CodeNotAQuestion, "only a question can be answered")
		return
	}
	files, err := h.filesOf(ctx, messageID, workspaceID, userID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read the conversation")
		return
	}
	h.respond(w, r, turn{conversation: id, workspace: workspaceID, user: userID, title: title, follows: messageID,
		ask: Ask{Prompt: last.Text, History: slices.Clip(history[:len(history)-1]), Model: r.URL.Query().Get("model"), Pictures: pictures(files)}})
}

// keep writes one message and moves the conversation to the top of the list,
// naming it when title is not empty, in one transaction.
func (h *Handlers) keep(ctx context.Context, conversationID, workspaceID, userID string, parent *string,
	role, text string, tools []string, degraded bool, model, title string, files []File, widgets []Widget) (Message, error) {
	if tools == nil {
		tools = []string{}
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return Message{}, err
	}
	shown, err := json.Marshal(widgets)
	if err != nil || widgets == nil {
		shown = []byte("[]")
	}
	var m Message
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx,
			`INSERT INTO workspace.messages (conversation_id, workspace_id, user_id, parent_id, role, content, tools, degraded, model, widgets)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+messageColumns,
			conversationID, workspaceID, userID, parent, role, text, encoded, degraded, model, shown)
		var raw, ui []byte
		if err := row.Scan(&m.ID, &m.ParentID, &m.Role, &m.Content, &raw, &m.Degraded, &m.CreatedAt, &m.Model, &ui); err != nil {
			return err
		}
		m.Tools = tools
		m.Widgets = widgets
		if m.Files, err = keepFiles(ctx, tx, m.ID, workspaceID, userID, files); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`UPDATE workspace.conversations SET updated_at = now(), title = CASE WHEN $4 = '' THEN title ELSE $4 END
			  WHERE id = $1 AND workspace_id = $2 AND user_id = $3`,
			conversationID, workspaceID, userID, title)
		return err
	})
	return m, err
}
