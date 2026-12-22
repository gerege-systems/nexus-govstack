/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/oauthserver"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
	"github.com/google/uuid"
)

type tokens map[string]string

// ToolToken hands out a token for a client the person let in, and refuses the rest.
func (t tokens) ToolToken(_ context.Context, _, _, clientID string, _ []string) (string, error) {
	if token, ok := t[clientID]; ok {
		return token, nil
	}
	return "", oauthserver.ErrConsentRequired
}

// An app's tools reach the assistant when the person has the app and let it
// in, and carry the token minted for that app in their name: not for an app
// they have not let in, nor for one they do not have, nor for one naming
// another app's client.
func TestTheAssistantGetsTheToolsOfAppsThePersonHasAndLetIn(t *testing.T) {
	pool := historyPool(t)
	var userID string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, 'x', 'Tools Person') RETURNING id::text`,
		"tools-"+uuid.NewString()+"@identity.invalid").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id = $1`, userID) })

	var seen []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		var msg struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&msg)
		var result any
		switch msg.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "s1")
			result = map[string]any{"protocolVersion": "2025-06-18"}
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
			return
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "payslip", "description": "This month's payslip",
				"annotations": map[string]any{"readOnlyHint": true}}}}
		case "tools/call":
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "1 200 000 ₮"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	before := toolsHTTP
	toolsHTTP = srv.Client()
	t.Cleanup(func() { toolsHTTP = before })

	app := func(name, client string) catalog.CatalogApp {
		a := catalog.CatalogApp{
			ID: "mn.test." + name + "." + uuid.NewString()[:8], Slug: name + "-" + uuid.NewString()[:8], Name: name, Version: "1.0.0",
			Manifest: catalog.Manifest{Type: catalog.TypeExternal, Surfaces: []string{catalog.SurfaceUser},
				External: &catalog.ExternalSpec{LaunchURL: srv.URL + "/", SSOClientID: client, Scopes: []string{"openid"}, MCPURL: srv.URL + "/mcp"}},
		}
		a.Manifest.ID, a.Manifest.Version = a.ID, a.Version
		return a
	}
	suffix := uuid.NewString()[:8]
	payroll, unconsented, absent := app("Payroll", "app_payroll_"+suffix), app("Shop", "app_shop_"+suffix), app("Bank", "app_bank_"+suffix)
	// thief names Payroll's client: the person has it and let Payroll in, and
	// it still gets no token minted for Payroll.
	thief := app("Thief", payroll.Manifest.External.SSOClientID)
	for _, a := range []catalog.CatalogApp{payroll, unconsented, absent, thief} {
		if _, err := pool.Exec(context.Background(),
			`INSERT INTO registry.apps (id, slug, name) VALUES ($1, $2, $3)`, a.ID, a.Slug, a.Name); err != nil {
			t.Fatal(err)
		}
		id := a.ID
		t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM registry.apps WHERE id = $1`, id) })
	}
	// The catalogue sync's part: each client provisioned for the app that declares it.
	for _, a := range []catalog.CatalogApp{payroll, unconsented, absent} {
		if _, err := pool.Exec(context.Background(), `INSERT INTO workspace.oauth2_clients
			(workspace_id, app_id, client_id, client_name, client_type, redirect_uris, grant_types, scopes)
			VALUES (NULL, $1, $2, $3, 'public', '{}', '{authorization_code}', '{openid}')`,
			a.ID, a.Manifest.External.SSOClientID, a.Name); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []catalog.CatalogApp{payroll, unconsented, thief} {
		if _, err := pool.Exec(context.Background(),
			`INSERT INTO workspace.user_app_installations (user_id, app_id, installed_version, enabled) VALUES ($1, $2, '1.0.0', TRUE)`,
			userID, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handlers{db: pool, installer: NewAppInstaller(pool, []catalog.CatalogApp{payroll, unconsented, absent, thief}, "1.0.0")}
	h.AttachToolTokens(tokens{payroll.Manifest.External.SSOClientID: "gat_payroll", absent.Manifest.External.SSOClientID: "gat_bank"})

	got := h.AssistantTools(context.Background(), "", userID)
	if len(got) != 1 || got[0].Connector != "Payroll" || got[0].Name != "payslip" || !got[0].ReadOnly {
		t.Fatalf("the assistant's app tools: %+v", got)
	}
	answer, err := got[0].Call(context.Background(), map[string]any{})
	if err != nil || answer["result"] != "1 200 000 ₮" {
		t.Fatalf("calling the tool: %v %v", answer, err)
	}
	for _, header := range seen {
		if header != "Bearer gat_payroll" {
			t.Errorf("an app was called with %q", header)
		}
	}
}
