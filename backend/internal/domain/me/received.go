/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * What a person's AI assistant sends into their Nexus.
 *
 * Claude, ChatGPT and Gemini speak the Model Context Protocol: the person adds
 * this deployment's /api/v1/mcp as a connector, signs in here once (OAuth,
 * internal/domain/oauthserver/connector.go), and from then on «send it to
 * Nexus» in a chat calls the send_to_nexus tool below. What arrives is kept in
 * registry.person_received (migration 00179), rings the bell, and is read at
 * /me/received.
 */

package me

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Connector is the authorization server's half: who holds a token, and the
// issuer a client signs in at. Handed in by the host (server.go), like the
// session gate, so this package does not import the workspace plane.
type Connector interface {
	Issuer() string
	ConnectorUser(ctx context.Context, token string) (userID, assistant string, ok bool)
}

const (
	receivedTitleMax = 200
	receivedBodyMax  = 200000
	mcpPath          = "/api/v1/mcp"
)

// Received is one thing an assistant sent.
type Received struct {
	ID        string     `json:"id"`
	Source    string     `json:"source"`
	Title     string     `json:"title"`
	Body      string     `json:"body,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	ReadAt    *time.Time `json:"read_at"`
	// Kind, in the list only: "table" or "doc", as for a page (bodyKind).
	Kind string `json:"kind,omitempty"`
}

var errReceivedInvalid = errors.New("invalid")

// Receive keeps what an assistant sent and rings the person's bell.
func (s *Store) Receive(ctx context.Context, userID, source, title, body string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > receivedTitleMax {
		return "", fmt.Errorf("%w: title is required and at most %d characters", errReceivedInvalid, receivedTitleMax)
	}
	if strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > receivedBodyMax {
		return "", fmt.Errorf("%w: content is required and at most %d characters", errReceivedInvalid, receivedBodyMax)
	}
	var id string
	if err := s.db.QueryRow(ctx,
		`INSERT INTO registry.user_received (user_id, source, title, body) VALUES ($1, $2, $3, $4) RETURNING id::text`,
		userID, source, title, body).Scan(&id); err != nil {
		return "", err
	}
	// The bell is a courtesy: the row is kept whether or not it rings.
	_ = s.Notify(ctx, nexus.Notification{
		UserID: userID, App: "assistant", Key: "received-" + id, Kind: "assistant.received",
		Title: map[string]string{"mn": source + "-аас ирсэн", "en": "From " + source},
		Body:  map[string]string{"mn": title, "en": title},
		Link:  "/account/received/" + id,
	})
	return id, nil
}

// bodyKind is the SQL that reads a body's kind: a markdown table's separator
// row (|---|---|) makes it a "table", anything else a "doc".
const bodyKind = `CASE WHEN body ~ '\|\s*:?-{3,}:?\s*\|' THEN 'table' ELSE 'doc' END`

func (s *Store) receivedList(ctx context.Context, userID string) ([]Received, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id::text, source, title, '', created_at, read_at, `+bodyKind+` FROM registry.user_received
		  WHERE user_id = $1 ORDER BY created_at DESC, id DESC LIMIT 200`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Received])
}

// receivedOne reads one, and marks it read.
func (s *Store) receivedOne(ctx context.Context, userID, id string) (Received, error) {
	var item Received
	err := s.db.QueryRow(ctx,
		`UPDATE registry.user_received SET read_at = coalesce(read_at, now())
		  WHERE user_id = $1 AND id = $2
		  RETURNING id::text, source, title, body, created_at, read_at`, userID, id).
		Scan(&item.ID, &item.Source, &item.Title, &item.Body, &item.CreatedAt, &item.ReadAt)
	return item, err
}

func (s *Store) HandleReceivedList(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	items, err := s.receivedList(r.Context(), userID)
	if err != nil {
		httpx.ServerError(w, r, err, "failed to read what was received")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Store) HandleReceived(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	if uuid.Validate(id) != nil {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method == http.MethodDelete {
		if _, err := s.db.Exec(r.Context(),
			`DELETE FROM registry.user_received WHERE user_id = $1 AND id = $2`, userID, id); err != nil {
			httpx.ServerError(w, r, err, "failed to delete")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	item, err := s.receivedOne(r.Context(), userID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	} else if err != nil {
		httpx.ServerError(w, r, err, "failed to read")
		return
	}
	httpx.JSON(w, http.StatusOK, item)
}

// MCPRoutes mount the assistants' endpoint and the metadata that names where
// to sign in for it (RFC 9728). Under /api/ because every deployment's proxy
// already sends that to the API; and, when MCP_HOST names a host of its own
// (mcp.nexus.gerege.net, its proxy sending everything to the API), at that
// host's /mcp, which is the address a person pastes.
func (s *Store) MCPRoutes(r chi.Router, c Connector) {
	meta := func(w http.ResponseWriter, r *http.Request) {
		resource, _ := mcpEndpoint(r, c)
		httpx.JSON(w, http.StatusOK, map[string]any{
			"resource":                 resource,
			"resource_name":            config.BrandName(),
			"authorization_servers":    []string{c.Issuer()},
			"scopes_supported":         []string{"nexus.send", "offline_access"},
			"bearer_methods_supported": []string{"header"},
			// Not RFC 9728's: the address a person pastes into an assistant,
			// which the «AI-аас ирсэн» page shows.
			"connect_url": connectURL(c),
		})
	}
	serve := func(w http.ResponseWriter, r *http.Request) { s.handleMCP(w, r, c) }
	r.Get(mcpPath+"/metadata", meta)
	r.Post(mcpPath, serve)
	if os.Getenv("MCP_HOST") != "" {
		r.Post("/mcp", serve)
		r.Get("/.well-known/oauth-protected-resource", meta)
		r.Get("/.well-known/oauth-protected-resource/mcp", meta)
	}
}

func connectURL(c Connector) string {
	if host := os.Getenv("MCP_HOST"); host != "" {
		scheme, _, _ := strings.Cut(c.Issuer(), "://")
		return scheme + "://" + host + "/mcp"
	}
	return c.Issuer() + mcpPath
}

// mcpEndpoint is the address this request reached the server at, and its
// metadata's: an assistant checks that the one names the other.
func mcpEndpoint(r *http.Request, c Connector) (resource, metadata string) {
	if host := os.Getenv("MCP_HOST"); host != "" && strings.EqualFold(r.Host, host) {
		scheme, _, _ := strings.Cut(c.Issuer(), "://")
		origin := scheme + "://" + host
		return origin + "/mcp", origin + "/.well-known/oauth-protected-resource/mcp"
	}
	return c.Issuer() + mcpPath, c.Issuer() + mcpPath + "/metadata"
}

type rpcRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// sendToolName stays what it is under every brand: an assistant a person has
// already connected calls the tool by this name, and renaming it would break
// that connector.
const sendToolName = "send_to_nexus"

// sendTool is the one tool, described in the deployment's own name
// (config.BrandName): an assistant picks a tool by what its description says,
// and a person on a deployment called something else says «send it to» that
// name, not to Nexus.
func sendTool() map[string]any {
	name, short := config.BrandName(), config.BrandShortName()
	return map[string]any{
		"name":  sendToolName,
		"title": "Send to " + short,
		"description": "Save something from this conversation into the user's " + name + ", where they read it under " +
			"«Ирсэн» (Received). Use it when the user asks to send, save or put something into " + short + ". " +
			"Send the finished text itself, in Markdown, not a summary of it.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title":   map[string]any{"type": "string", "maxLength": receivedTitleMax, "description": "A short title, in the conversation's language"},
				"content": map[string]any{"type": "string", "maxLength": receivedBodyMax, "description": "The content, in Markdown"},
			},
			"required": []string{"title", "content"},
		},
		"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false, "openWorldHint": false},
	}
}

func (s *Store) handleMCP(w http.ResponseWriter, r *http.Request, c Connector) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	userID, assistant, ok := "", "", false
	if found {
		userID, assistant, ok = c.ConnectorUser(r.Context(), strings.TrimSpace(token))
	}
	if !ok {
		_, metadata := mcpEndpoint(r, c)
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s", scope="nexus.send offline_access"`, metadata))
		httpx.Error(w, http.StatusUnauthorized, "sign in to "+config.BrandShortName()+" first")
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		rpcReply(w, nil, nil, &rpcError{-32700, "parse error"})
		return
	}
	if len(req.ID) == 0 { // a notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := mcpVersions[1]
		if slices.Contains(mcpVersions, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		rpcReply(w, req.ID, map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "gerege-nexus", "title": config.BrandName(), "version": config.PlatformVersion},
			"instructions":    config.BrandName() + " is the user's own workspace. " + sendToolName + " puts what they ask for into it.",
		}, nil)
	case "ping":
		rpcReply(w, req.ID, map[string]any{}, nil)
	case "tools/list":
		rpcReply(w, req.ID, map[string]any{"tools": []any{sendTool()}}, nil)
	case "tools/call":
		var p struct {
			Name      string `json:"name"`
			Arguments struct {
				Title   string `json:"title"`
				Content string `json:"content"`
			} `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Name != sendToolName {
			rpcReply(w, req.ID, nil, &rpcError{-32602, "unknown tool"})
			return
		}
		id, err := s.Receive(r.Context(), userID, assistant, p.Arguments.Title, p.Arguments.Content)
		if err != nil {
			text := config.BrandShortName() + " could not save it."
			if errors.Is(err, errReceivedInvalid) {
				text = err.Error()
			}
			rpcReply(w, req.ID, toolText(text, true), nil)
			return
		}
		rpcReply(w, req.ID, toolText("Saved in "+config.BrandShortName()+": "+c.Issuer()+"/account/received/"+id, false), nil)
	default:
		rpcReply(w, req.ID, nil, &rpcError{-32601, "method not found"})
	}
}

func toolText(text string, isError bool) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func rpcReply(w http.ResponseWriter, id json.RawMessage, result any, rpcErr *rpcError) {
	if id == nil {
		id = json.RawMessage("null")
	}
	out := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		out["error"] = rpcErr
	} else {
		out["result"] = result
	}
	httpx.JSON(w, http.StatusOK, out)
}
