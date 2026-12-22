/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The MCP endpoint (received.go): no token is a 401 that names where to sign in,
 * and «send it to Nexus» keeps the text for the token's person and rings their bell.
 */

package me_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/me"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

type fakeConnector struct{ userID string }

func (fakeConnector) Issuer() string { return "https://nexus.example" }
func (f fakeConnector) ConnectorUser(_ context.Context, token string) (string, string, bool) {
	return f.userID, "Claude", token == "good"
}

func mcpCall(t *testing.T, h http.Handler, token, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func TestAnAssistantSendsIntoTheUsersNexus(t *testing.T) {
	pool := openPool(t)
	_, userID := seedUser(t, pool)
	r := chi.NewRouter()
	me.New(pool).MCPRoutes(r, fakeConnector{userID})

	rec, _ := mcpCall(t, r, "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	if rec.Code != http.StatusUnauthorized ||
		!strings.Contains(rec.Header().Get("WWW-Authenticate"), `resource_metadata="https://nexus.example/api/v1/mcp/metadata"`) {
		t.Fatalf("without a token: %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}

	_, out := mcpCall(t, r, "good", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if out["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize: %v", out)
	}
	if rec, _ := mcpCall(t, r, "good", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("a notification is accepted, got %d", rec.Code)
	}
	_, out = mcpCall(t, r, "good", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(rec2s(out), "send_to_nexus") {
		t.Fatalf("tools/list: %v", out)
	}

	_, out = mcpCall(t, r, "good", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_to_nexus","arguments":{"title":"Аяллын төлөвлөгөө","content":"# Өдөр 1\nХархорин"}}}`)
	if res := out["result"].(map[string]any); res["isError"] != false {
		t.Fatalf("tools/call: %v", out)
	}
	var source, title, body string
	if err := pool.QueryRow(context.Background(),
		`SELECT source, title, body FROM registry.user_received WHERE user_id = $1`, userID).Scan(&source, &title, &body); err != nil {
		t.Fatal(err)
	}
	if source != "Claude" || title != "Аяллын төлөвлөгөө" || body != "# Өдөр 1\nХархорин" {
		t.Fatalf("kept %q %q %q", source, title, body)
	}
	var rang int
	_ = pool.QueryRow(context.Background(),
		`SELECT count(*) FROM registry.notifications WHERE user_id = $1 AND kind = 'assistant.received'`, userID).Scan(&rang)
	if rang != 1 {
		t.Fatalf("the bell rang %d times", rang)
	}

	_, out = mcpCall(t, r, "good", `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"send_to_nexus","arguments":{"title":" ","content":"x"}}}`)
	if out["result"].(map[string]any)["isError"] != true {
		t.Fatalf("an empty title is the tool's error: %v", out)
	}
}

// On a host of its own (MCP_HOST) the endpoint is that host's /mcp, and its
// metadata says so: an assistant refuses a resource that is not the address it called.
func TestTheEndpointAnswersOnItsOwnHost(t *testing.T) {
	t.Setenv("MCP_HOST", "mcp.nexus.example")
	pool := openPool(t)
	_, userID := seedUser(t, pool)
	r := chi.NewRouter()
	me.New(pool).MCPRoutes(r, fakeConnector{userID})

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Host = "mcp.nexus.example"
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized ||
		!strings.Contains(rec.Header().Get("WWW-Authenticate"), `"https://mcp.nexus.example/.well-known/oauth-protected-resource/mcp"`) {
		t.Fatalf("on its host without a token: %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	req = httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", nil)
	req.Host = "mcp.nexus.example"
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var meta map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &meta)
	if meta["resource"] != "https://mcp.nexus.example/mcp" || meta["connect_url"] != "https://mcp.nexus.example/mcp" {
		t.Fatalf("metadata on its host: %v", meta)
	}
	_, out := mcpCall(t, r, "good", `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if out["result"] == nil {
		t.Fatalf("the API's own address still answers: %v", out)
	}
}

// What arrived is read back through the person's own session, as the
// workspace role the gate puts it in, and nobody else's session reads it.
func TestTheUserReadsWhatTheirAssistantSent(t *testing.T) {
	pool := openPool(t)
	_, mine := seedUser(t, pool)
	_, theirs := seedUser(t, pool)
	// Guarded, as the server's pool is: a session binds the workspace role,
	// so the grants and person_isolation are what is tested, not the WHERE.
	store := me.New(guardedPool(t))
	id, err := me.New(pool).Receive(context.Background(), mine, "ChatGPT", "Захидал", "Сайн байна уу")
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Get("/api/v1/me/received", store.HandleReceivedList)
	r.Get("/api/v1/me/received/{id}", store.HandleReceived)
	get := func(userID, path string) (int, string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(nexus.WithUserScope(nexus.WithUser(context.Background(), nexus.UserClaims{UserID: userID})))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if code, body := get(mine, "/api/v1/me/received"); code != http.StatusOK || !strings.Contains(body, "Захидал") {
		t.Fatalf("my list: %d %s", code, body)
	}
	if code, body := get(mine, "/api/v1/me/received/"+id); code != http.StatusOK || !strings.Contains(body, "Сайн байна уу") {
		t.Fatalf("my item: %d %s", code, body)
	}
	if code, body := get(theirs, "/api/v1/me/received"); code != http.StatusOK || strings.Contains(body, "Захидал") {
		t.Fatalf("another person's list: %d %s", code, body)
	}
	if code, _ := get(theirs, "/api/v1/me/received/"+id); code != http.StatusNotFound {
		t.Fatalf("another person's read of mine: %d", code)
	}
}

func guardedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(testutil.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	guard := &dbguard.Guard{}
	guard.Install(cfg)
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := guard.Probe(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if !guard.Enabled() {
		testutil.Skip(t, "the test database carries no row-level security policies")
	}
	return pool
}

func rec2s(v any) string { b, _ := json.Marshal(v); return string(b) }
