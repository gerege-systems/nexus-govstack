/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/llm/gemini"
)

// A connector's tool reaches the model with a name it may call and a schema
// it accepts, and the call goes back to the connector.
func TestAConnectorsToolIsDeclaredAndCalled(t *testing.T) {
	called := ""
	tools := []ConnectorTool{{
		Connector: "Google Calendar", Name: "list-events", Description: "Events",
		Parameters: map[string]any{"$schema": "x", "type": "object", "additionalProperties": false,
			"properties": map[string]any{"day": map[string]any{"type": []any{"string", "null"}}}},
		Call: func(_ context.Context, args map[string]any) (map[string]any, error) {
			called, _ = args["day"].(string)
			return map[string]any{"result": "ok"}, nil
		},
	}}
	declarations, byName := connectorDeclarations(tools)
	if len(declarations) != 1 || declarations[0].Name != "c_google_calendar__list_events" {
		t.Fatalf("declarations: %+v", declarations)
	}
	params := declarations[0].Parameters
	if params["$schema"] != nil || params["additionalProperties"] != nil {
		t.Fatalf("the schema kept what a provider refuses: %v", params)
	}
	if day := params["properties"].(map[string]any)["day"].(map[string]any); day["type"] != "string" {
		t.Fatalf("a nullable type: %v", day)
	}
	got := callConnector(context.Background(), byName["c_google_calendar__list_events"], gemini.FunctionCall{Args: map[string]any{"day": "2026-11-03"}})
	if got["result"] != "ok" || called != "2026-11-03" {
		t.Fatalf("call: %v %q", got, called)
	}
}
