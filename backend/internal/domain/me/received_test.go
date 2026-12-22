/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * What the MCP endpoint (received.go) calls itself: the deployment's name, and
 * the tool's own name the same under every brand.
 */

package me_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/me"
)

// mcpNames reads what an assistant is told: the server's title, the resource's
// name, and the one tool.
func mcpNames(t *testing.T) (server, resource string, tool map[string]any) {
	t.Helper()
	r := chi.NewRouter()
	me.New(nil).MCPRoutes(r, fakeConnector{"u"})

	_, out := mcpCall(t, r, "good", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	server, _ = out["result"].(map[string]any)["serverInfo"].(map[string]any)["title"].(string)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/metadata", nil))
	if i := strings.Index(rec.Body.String(), `"resource_name":"`); i >= 0 {
		resource, _, _ = strings.Cut(rec.Body.String()[i+len(`"resource_name":"`):], `"`)
	}

	_, out = mcpCall(t, r, "good", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tool = out["result"].(map[string]any)["tools"].([]any)[0].(map[string]any)
	return server, resource, tool
}

// The default deployment's words are the ones connectors already added have
// been reading: a change here changes what every one of them is told.
func TestTheDefaultDeploymentIsStillNexus(t *testing.T) {
	t.Setenv("BRAND_NAME", "")
	server, resource, tool := mcpNames(t)
	if server != "Gerege Nexus" || resource != "Gerege Nexus" {
		t.Errorf("server %q, resource %q; both are Gerege Nexus", server, resource)
	}
	if tool["name"] != "send_to_nexus" || tool["title"] != "Send to Nexus" {
		t.Errorf("tool %v / %v", tool["name"], tool["title"])
	}
	const want = "Save something from this conversation into the user's Gerege Nexus, where they read it under " +
		"«Ирсэн» (Received). Use it when the user asks to send, save or put something into Nexus. " +
		"Send the finished text itself, in Markdown, not a summary of it."
	if tool["description"] != want {
		t.Errorf("the description changed:\n%v", tool["description"])
	}
}

// A deployment under its own name tells its people to say «send it to» that
// name (the /assistants page), so that is the name the description has to
// give the assistant. The tool's name does not move: a connector somebody
// already added calls it.
func TestTheToolIsDescribedInTheDeploymentsName(t *testing.T) {
	t.Setenv("BRAND_NAME", "Vending.mn")
	server, resource, tool := mcpNames(t)
	if server != "Vending.mn" || resource != "Vending.mn" {
		t.Errorf("server %q, resource %q; both follow BRAND_NAME", server, resource)
	}
	if tool["name"] != "send_to_nexus" {
		t.Errorf("the tool was renamed to %v", tool["name"])
	}
	description, _ := tool["description"].(string)
	if tool["title"] != "Send to Vending.mn" || !strings.Contains(description, "put something into Vending.mn.") {
		t.Errorf("the tool does not name the deployment: %v / %s", tool["title"], description)
	}
	if strings.Contains(description, "Nexus") {
		t.Errorf("the built-in name is still in the description: %s", description)
	}
}
