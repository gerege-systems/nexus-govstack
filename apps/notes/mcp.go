package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
)

// mcp is the app's tools for the assistant, over MCP's streamable HTTP
// transport without sessions: each request carries an access token the
// platform issued to this app in a person's name, and the app asks the
// platform whose it is (appsdk.Verifier.Introspect) before it reads a note.
type mcp struct {
	store store
	check checker
}

const protocol = "2025-06-18"

var tools = []map[string]any{
	{
		"name": "list_notes", "description": "The person's latest notes in this workspace, newest first.",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "description": "How many, 10 when left out."},
		}},
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name": "add_note", "description": "Write a new note for the person.",
		"inputSchema": map[string]any{"type": "object", "required": []string{"body"}, "properties": map[string]any{
			"body": map[string]any{"type": "string", "maxLength": MaxBody},
		}},
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false},
	},
}

func (m mcp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	caller, err := m.check.Introspect(r.Context(), token)
	if token == "" || err != nil || caller.WorkspaceID == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="notes"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&msg) != nil {
		reply(w, nil, nil, &rpcError{Code: -32700, Message: "parse error"})
		return
	}
	if len(msg.ID) == 0 { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	owner := Owner{Workspace: caller.WorkspaceID, User: caller.UserID}
	switch msg.Method {
	case "initialize":
		reply(w, msg.ID, map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "notes", "version": "1"}}, nil)
	case "tools/list":
		reply(w, msg.ID, map[string]any{"tools": tools}, nil)
	case "tools/call":
		text, err := m.call(r.Context(), owner, msg.Params.Name, msg.Params.Arguments)
		if err != nil {
			reply(w, msg.ID, map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": err.Error()}}}, nil)
			return
		}
		reply(w, msg.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": text}}}, nil)
	default:
		reply(w, msg.ID, nil, &rpcError{Code: -32601, Message: "method not found"})
	}
}

// errFailed is what the assistant is told when the store fails: the reason
// stays in this app's log.
var errFailed = errors.New("the notes could not be reached, try again")

func (m mcp) call(ctx context.Context, o Owner, name string, args map[string]any) (string, error) {
	switch name {
	case "list_notes":
		limit := 10
		if n, ok := args["limit"].(float64); ok && n >= 1 && n <= 50 {
			limit = int(n)
		}
		notes, err := m.store.list(ctx, o, limit)
		if err != nil {
			slog.Error("notes: list for a tool", "error", err)
			return "", errFailed
		}
		if len(notes) == 0 {
			return "No notes yet.", nil
		}
		var b strings.Builder
		for _, n := range notes {
			fmt.Fprintf(&b, "- %s (%s)\n", n.Body, n.CreatedAt.Format("2006.01.02 15:04"))
		}
		return b.String(), nil
	case "add_note":
		body, _ := args["body"].(string)
		note, err := m.store.add(ctx, o, body)
		if errors.Is(err, ErrEmpty) || errors.Is(err, ErrTooLong) {
			return "", err
		}
		if err != nil {
			slog.Error("notes: add for a tool", "error", err)
			return "", errFailed
		}
		return "Saved the note " + note.ID + ".", nil
	}
	return "", fmt.Errorf("no tool called %q", name)
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func reply(w http.ResponseWriter, id json.RawMessage, result any, failure *rpcError) {
	answer := map[string]any{"jsonrpc": "2.0", "id": id}
	if failure != nil {
		answer["error"] = failure
	} else {
		answer["result"] = result
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}
