/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The assistant's connectors (connectors.go, connector_oauth.go): a person's own MCP
 * address hands the assistant its tools, and a catalogue one is signed in to
 * the way MCP's authorisation spec has a client do it.
 */

package me_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/me"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// mcpAnswer serves tools/list and tools/call for one tool, "echo".
func mcpAnswer(w http.ResponseWriter, r *http.Request) {
	var msg struct {
		ID     any    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Arguments map[string]any `json:"arguments"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&msg)
	var result any = map[string]any{}
	switch msg.Method {
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
		return
	case "tools/list":
		result = map[string]any{"tools": []map[string]any{{"name": "echo", "description": "Say it back",
			"inputSchema": map[string]any{"type": "object", "$schema": "x", "properties": map[string]any{"text": map[string]any{"type": "string"}}}}}}
	case "tools/call":
		result = map[string]any{"content": []map[string]any{{"type": "text", "text": fmt.Sprint(msg.Params.Arguments["text"])}}}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
}

func TestAUsersOwnConnectorLendsTheAssistantItsTools(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(mcpAnswer))
	defer srv.Close()
	defer me.UseMCPHTTP(srv.Client())()

	pool := openPool(t)
	_, userID := seedUser(t, pool)
	store := me.New(pool)
	ctx := nexus.WithUserScope(nexus.WithUser(context.Background(), nexus.UserClaims{UserID: userID}))
	r := chi.NewRouter()
	r.Post("/connectors", store.HandleConnectors)
	r.Patch("/connectors/{id}", store.HandleConnector)
	req := httptest.NewRequest(http.MethodPost, "/connectors", strings.NewReader(`{"name":"Mine","url":"`+srv.URL+`/mcp"}`)).WithContext(ctx)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}

	tools := store.AssistantConnectors(ctx, userID)
	if len(tools) != 1 || tools[0].Connector != "Mine" || tools[0].Name != "echo" {
		t.Fatalf("tools: %+v", tools)
	}
	got, err := tools[0].Call(ctx, map[string]any{"text": "сайн уу"})
	if err != nil || got["result"] != "сайн уу" {
		t.Fatalf("call: %v %v", got, err)
	}

	if rec := httptest.NewRecorder(); true {
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/connectors", strings.NewReader(`{"name":"Plain","url":"http://example.com/mcp"}`)).WithContext(ctx))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("a plain-http address was kept: %d", rec.Code)
		}
	}
}

// A sign-in nobody finished in time is not waiting any more: the answer is the
// same as for a state that was never issued, and what was kept for it is gone.
func TestAConnectorSignInLeftTooLongIsNotFinished(t *testing.T) {
	pool := openPool(t)
	_, userID := seedUser(t, pool)
	store := me.New(pool)
	ctx := nexus.WithUserScope(nexus.WithUser(context.Background(), nexus.UserClaims{UserID: userID}))

	stale := me.NewConnectorState(time.Now().Add(-time.Hour))
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO registry.user_connectors
		        (user_id, catalog, name, url, client_id, token_endpoint, oauth_state, oauth_verifier, redirect_uri)
		 VALUES ($1, 'linear', 'Linear', 'https://provider.example/mcp', 'nexus-client',
		         'https://provider.example/token', $2, '\x00'::bytea, 'https://nexus.example/connectors/callback')`,
		userID, stale); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	store.HandleConnectCallback(rec, httptest.NewRequest(http.MethodPost, "/connectors/callback",
		strings.NewReader(`{"state":"`+stale+`","code":"the-code"}`)).WithContext(ctx))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("an expired sign-in: %d %s", rec.Code, rec.Body)
	}
	var cleared bool
	if err := pool.QueryRow(context.Background(),
		`SELECT oauth_state IS NULL AND oauth_verifier IS NULL FROM registry.user_connectors WHERE user_id = $1`,
		userID).Scan(&cleared); err != nil {
		t.Fatal(err)
	}
	if !cleared {
		t.Fatal("the expired sign-in's state and verifier were kept")
	}
}

func TestACatalogueConnectorIsSignedInToWithOAuth(t *testing.T) {
	t.Setenv("INTEGRATION_ENCRYPTION_KEY", "a test key that is long enough to hash")
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer the-access" {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+srv.URL+`/.well-known/oauth-protected-resource/mcp"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mcpAnswer(w, r)
		case "/.well-known/oauth-protected-resource/mcp":
			_ = json.NewEncoder(w).Encode(map[string]any{"authorization_servers": []string{srv.URL}})
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint": srv.URL + "/token", "registration_endpoint": srv.URL + "/register"})
		case "/register":
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "nexus-client"})
		case "/token":
			_ = r.ParseForm()
			if r.Form.Get("code") != "the-code" || r.Form.Get("client_id") != "nexus-client" || r.Form.Get("code_verifier") == "" {
				http.Error(w, "bad grant", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "the-access", "refresh_token": "r", "expires_in": 3600})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer me.UseMCPHTTP(srv.Client())()
	t.Setenv("ALLOWED_ORIGINS", "https://nexus.example")
	restore := me.UseCatalogURL("linear", srv.URL+"/mcp")
	defer restore()

	pool := openPool(t)
	_, userID := seedUser(t, pool)
	store := me.New(pool)
	ctx := nexus.WithUserScope(nexus.WithUser(context.Background(), nexus.UserClaims{UserID: userID}))
	r := chi.NewRouter()
	r.Post("/connectors/callback", store.HandleConnectCallback)
	r.Post("/connectors/{id}/connect", store.HandleConnect)
	call := func(path, body string) (int, string) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(ctx))
		return rec.Code, rec.Body.String()
	}

	if code, _ := call("/connectors/catalog%3Alinear/connect", `{"redirect":"https://elsewhere.example/connectors/callback"}`); code != http.StatusBadRequest {
		t.Fatalf("a foreign return address: %d", code)
	}
	code, body := call("/connectors/catalog%3Alinear/connect", `{"redirect":"https://nexus.example/connectors/callback"}`)
	if code != http.StatusOK {
		t.Fatalf("connect: %d %s", code, body)
	}
	var started struct {
		URL string `json:"authorization_url"`
	}
	_ = json.Unmarshal([]byte(body), &started)
	address, _ := url.Parse(started.URL)
	q := address.Query()
	if address.Path != "/authorize" || q.Get("client_id") != "nexus-client" || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
		t.Fatalf("the sign-in address: %s", started.URL)
	}
	if store.AssistantConnectors(ctx, userID) != nil {
		t.Fatal("tools before the sign-in finished")
	}
	if code, body := call("/connectors/callback", `{"state":"`+q.Get("state")+`","code":"the-code"}`); code != http.StatusOK {
		t.Fatalf("callback: %d %s", code, body)
	}
	tools := store.AssistantConnectors(ctx, userID)
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools after signing in: %+v", tools)
	}
}
