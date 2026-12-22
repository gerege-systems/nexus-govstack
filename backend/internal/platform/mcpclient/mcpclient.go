/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package mcpclient speaks to a remote MCP server over Streamable HTTP: the
// assistant's way to another service's tools (a person's connectors,
// internal/domain/me/connectors.go).
//
// It is stateless on purpose: every exchange initializes, carries the session
// id the server handed out, and is done. A connector is called a few times a
// conversation, not thousands of times a second, and a session that outlives
// a request is one more thing to expire.
package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ProtocolVersion is the MCP revision this client speaks.
const ProtocolVersion = "2025-06-18"

// ErrUnauthorized is a 401: the token is missing, expired or refused.
var ErrUnauthorized = errors.New("mcp: the server wants authorisation")

// Tool is one tool a server offers.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema map[string]any   `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// ToolAnnotations are the hints MCP lets a server give about a tool. Unset is
// not false: the protocol's defaults are readOnlyHint false, destructiveHint true.
type ToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
}

// ReadOnly reports whether the server says, in so many words, that the tool
// changes nothing: readOnlyHint true and not also destructiveHint true. Every
// other tool — no annotations, no hint, a contradiction — is taken to change
// state.
func (t Tool) ReadOnly() bool {
	a := t.Annotations
	if a == nil || a.ReadOnlyHint == nil || !*a.ReadOnlyHint {
		return false
	}
	return a.DestructiveHint == nil || !*a.DestructiveHint
}

// Client talks to one server.
type Client struct {
	HTTP  *http.Client
	URL   string
	Token string // a bearer token, or ""
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

// post sends one JSON-RPC message and reads the answer to it, whether the
// server answers with JSON or with an event stream.
func (c *Client) post(ctx context.Context, session string, msg map[string]any) (json.RawMessage, string, error) {
	body, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", ProtocolVersion)
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = res.Body.Close() }()
	if s := res.Header.Get("Mcp-Session-Id"); s != "" {
		session = s
	}
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return nil, session, ErrUnauthorized
	case res.StatusCode == http.StatusAccepted:
		return nil, session, nil // a notification, acknowledged
	case res.StatusCode >= 300:
		snippet, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return nil, session, fmt.Errorf("mcp: %s answered %d: %s", c.URL, res.StatusCode, strings.TrimSpace(string(snippet)))
	}
	reader := io.LimitReader(res.Body, 4<<20)
	var answer rpcResponse
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		answer, err = fromStream(reader, msg["id"])
	} else {
		err = json.NewDecoder(reader).Decode(&answer)
	}
	if err != nil {
		return nil, session, fmt.Errorf("mcp: read the answer: %w", err)
	}
	if answer.Error != nil {
		return nil, session, fmt.Errorf("mcp: %s", answer.Error.Message)
	}
	return answer.Result, session, nil
}

// fromStream finds, among the stream's events, the response to the request id.
func fromStream(r io.Reader, id any) (rpcResponse, error) {
	want, _ := json.Marshal(id)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	var data strings.Builder
	flush := func() (rpcResponse, bool) {
		defer data.Reset()
		var answer rpcResponse
		if data.Len() == 0 || json.Unmarshal([]byte(data.String()), &answer) != nil {
			return answer, false
		}
		return answer, bytes.Equal(answer.ID, want)
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if answer, ok := flush(); ok {
				return answer, nil
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			data.WriteString(strings.TrimPrefix(rest, " "))
		}
	}
	if answer, ok := flush(); ok {
		return answer, nil
	}
	if err := scanner.Err(); err != nil {
		return rpcResponse{}, err
	}
	return rpcResponse{}, errors.New("the stream ended without the answer")
}

// open initializes a session and returns its id ("" when the server keeps none).
func (c *Client) open(ctx context.Context) (string, error) {
	_, session, err := c.post(ctx, "", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "gerege-nexus", "version": "1"},
		},
	})
	if err != nil {
		return "", err
	}
	if _, _, err := c.post(ctx, session, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		return "", err
	}
	return session, nil
}

// Tools lists what the server offers.
func (c *Client) Tools(ctx context.Context) ([]Tool, error) {
	session, err := c.open(ctx)
	if err != nil {
		return nil, err
	}
	raw, _, err := c.post(ctx, session, map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []Tool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("mcp: read the tools: %w", err)
	}
	return out.Tools, nil
}

// Call runs one tool and answers what it returned, as text where it can.
func (c *Client) Call(ctx context.Context, name string, args map[string]any) (map[string]any, error) {
	session, err := c.open(ctx)
	if err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, _, err := c.post(ctx, session, map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args},
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Resource struct {
				URI      string `json:"uri"`
				MimeType string `json:"mimeType"`
				Text     string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("mcp: read the result: %w", err)
	}
	var text []string
	var ui []UI
	for _, part := range out.Content {
		switch {
		case part.Type == "text":
			text = append(text, part.Text)
		case part.Type == "resource" && strings.HasPrefix(part.Resource.URI, "ui://") && isHTML(part.Resource.MimeType) &&
			part.Resource.Text != "" && len(part.Resource.Text) <= MaxUI && len(ui) < MaxUIs:
			ui = append(ui, UI{URI: part.Resource.URI, HTML: part.Resource.Text})
		}
	}
	result := map[string]any{"result": strings.Join(text, "\n")}
	if out.IsError {
		result = map[string]any{"error": strings.Join(text, "\n")}
	}
	if len(ui) > 0 {
		result[UIKey] = ui
	}
	return result, nil
}

// UI is an interface a tool returned to be shown to the person (an MCP-UI
// resource: a ui:// URI and its HTML). It is the person's to see, never the
// model's to read: the shell draws it in the sandboxed artifact frame.
type UI struct {
	URI  string `json:"uri"`
	HTML string `json:"html"`
}

const (
	// UIKey is where Call puts a result's UI; the caller takes it out before
	// the result goes anywhere else.
	UIKey = "_ui"
	// MaxUI bounds one UI's HTML; MaxUIs how many one result may carry.
	MaxUI  = 256 << 10
	MaxUIs = 4
)

func isHTML(mime string) bool {
	return mime == "text/html" || strings.HasPrefix(mime, "text/html;")
}
