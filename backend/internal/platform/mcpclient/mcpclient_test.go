/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeServer answers like a remote MCP server: a session on initialize, the
// session required after it, and — when stream is on — answers as events.
func fakeServer(t *testing.T, stream bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var msg struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		if msg.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != "s1" {
			http.Error(w, "no session", http.StatusBadRequest)
			return
		}
		var result any
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "s1")
			result = map[string]any{"protocolVersion": ProtocolVersion}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "search", "description": "Search issues"}}}
		case "tools/call":
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": fmt.Sprint("found ", msg.Params.Arguments["q"])}}}
		}
		answer, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\ndata: %s\n\n", answer)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(answer)
	}))
}

func TestAToolIsListedAndCalled(t *testing.T) {
	for _, stream := range []bool{false, true} {
		srv := fakeServer(t, stream)
		c := &Client{HTTP: srv.Client(), URL: srv.URL, Token: "secret"}
		tools, err := c.Tools(context.Background())
		if err != nil || len(tools) != 1 || tools[0].Name != "search" {
			t.Fatalf("stream=%v tools: %v %v", stream, tools, err)
		}
		got, err := c.Call(context.Background(), "search", map[string]any{"q": "bug"})
		if err != nil || got["result"] != "found bug" {
			t.Fatalf("stream=%v call: %v %v", stream, got, err)
		}
		c.Token = "wrong"
		if _, err := c.Tools(context.Background()); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("stream=%v a refused token: %v", stream, err)
		}
		srv.Close()
	}
}

// Only a tool its server calls read-only, in so many words, is read-only.
func TestOnlyAnExplicitReadOnlyHintIsReadOnly(t *testing.T) {
	for _, c := range []struct {
		raw  string
		want bool
	}{
		{`{"name":"a"}`, false},
		{`{"name":"a","annotations":{}}`, false},
		{`{"name":"a","annotations":{"readOnlyHint":false}}`, false},
		{`{"name":"a","annotations":{"destructiveHint":false}}`, false},
		{`{"name":"a","annotations":{"readOnlyHint":true}}`, true},
		{`{"name":"a","annotations":{"readOnlyHint":true,"destructiveHint":false}}`, true},
		{`{"name":"a","annotations":{"readOnlyHint":true,"destructiveHint":true}}`, false},
	} {
		var tool Tool
		if err := json.Unmarshal([]byte(c.raw), &tool); err != nil {
			t.Fatal(err)
		}
		if got := tool.ReadOnly(); got != c.want {
			t.Errorf("%s: ReadOnly() = %v, want %v", c.raw, got, c.want)
		}
	}
}

// A tool's ui:// HTML resource is carried apart from its text, bounded; any
// other resource is not.
func TestAToolsInterfaceIsCarriedApart(t *testing.T) {
	big := strings.Repeat("x", MaxUI+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var msg struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		var result any = map[string]any{"protocolVersion": ProtocolVersion}
		switch msg.Method {
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/call":
			result = map[string]any{"content": []map[string]any{
				{"type": "text", "text": "sunny"},
				{"type": "resource", "resource": map[string]any{"uri": "ui://weather/today", "mimeType": "text/html", "text": "<b>sun</b>"}},
				{"type": "resource", "resource": map[string]any{"uri": "file:///etc/passwd", "mimeType": "text/html", "text": "<b>no</b>"}},
				{"type": "resource", "resource": map[string]any{"uri": "ui://weather/raw", "mimeType": "text/plain", "text": "no"}},
				{"type": "resource", "resource": map[string]any{"uri": "ui://weather/big", "mimeType": "text/html", "text": big}},
			}}
		}
		answer, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(answer)
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), URL: srv.URL}
	got, err := c.Call(context.Background(), "forecast", nil)
	if err != nil {
		t.Fatal(err)
	}
	ui, _ := got[UIKey].([]UI)
	if got["result"] != "sunny" || len(ui) != 1 || ui[0] != (UI{URI: "ui://weather/today", HTML: "<b>sun</b>"}) {
		t.Fatalf("got %+v", got)
	}
}
