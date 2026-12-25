/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"regexp"
	"strings"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/llm/gemini"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/mcpclient"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// ConnectorTool is one tool of a service the person connected (an MCP
// server, internal/domain/me/connectors.go).
type ConnectorTool struct {
	Connector   string
	Name        string
	Description string
	Parameters  map[string]any
	// ReadOnly is the server's word that the tool changes nothing. Every other
	// tool is a state change, which runs only once the person confirms that
	// exact call (confirm.go).
	ReadOnly bool
	Call     func(ctx context.Context, args map[string]any) (map[string]any, error)
}

// connectorsOf finds the tools of the person asking; nil until the server
// wires the person plane in (UseConnectors).
var connectorsOf func(ctx context.Context, userID string) []ConnectorTool

// UseConnectors tells the assistant where a person's connectors are.
func UseConnectors(source func(ctx context.Context, userID string) []ConnectorTool) {
	connectorsOf = source
}

func callerConnectors(ctx context.Context) []ConnectorTool {
	if connectorsOf == nil {
		return nil
	}
	claims, err := nexus.UserFromContext(ctx)
	if err != nil || claims.UserID == "" {
		return nil
	}
	return connectorsOf(ctx, claims.UserID)
}

// connectorPrefix starts every connector tool's name (toolName), and no other's.
const connectorPrefix = "c_"

var notAName = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

// toolName is a connector tool's name as the model may call it: letters,
// digits and underscores, at most 64, the connector first so two services'
// "search" stay two tools.
func toolName(t ConnectorTool) string {
	name := connectorPrefix + strings.Trim(notAName.ReplaceAllString(strings.ToLower(t.Connector), "_"), "_") + "__" + notAName.ReplaceAllString(t.Name, "_")
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}

// schemaKeys are the parts of a JSON Schema the model's function declarations
// take; the rest ($schema, additionalProperties, …) is refused by some
// providers, so it is left out.
var schemaKeys = map[string]bool{"type": true, "description": true, "enum": true, "required": true, "format": true, "nullable": true}

func cleanSchema(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		switch {
		case schemaKeys[k]:
			out[k] = v
		case k == "properties":
			if props, ok := v.(map[string]any); ok {
				clean := map[string]any{}
				for name, p := range props {
					if pm, ok := p.(map[string]any); ok {
						clean[name] = cleanSchema(pm)
					}
				}
				out[k] = clean
			}
		case k == "items":
			if im, ok := v.(map[string]any); ok {
				out[k] = cleanSchema(im)
			}
		}
	}
	if t, ok := out["type"].([]any); ok && len(t) > 0 { // ["string","null"] → "string"
		out["type"] = t[0]
	}
	if out["type"] == nil {
		out["type"] = "object"
	}
	if out["type"] == "object" && out["properties"] == nil {
		out["properties"] = map[string]any{}
	}
	return out
}

func connectorDeclarations(tools []ConnectorTool) ([]gemini.FunctionDeclaration, map[string]ConnectorTool) {
	declarations := make([]gemini.FunctionDeclaration, 0, len(tools))
	byName := map[string]ConnectorTool{}
	for _, t := range tools {
		name := toolName(t)
		if _, taken := byName[name]; taken {
			continue
		}
		byName[name] = t
		declarations = append(declarations, gemini.FunctionDeclaration{
			Name:        name,
			Description: "[" + t.Connector + "] " + t.Description,
			Parameters:  cleanSchema(t.Parameters),
		})
	}
	return declarations, byName
}

// callConnector runs a connector's tool; a failure is said, not hidden.
func callConnector(ctx context.Context, t ConnectorTool, call gemini.FunctionCall) map[string]any {
	result, err := t.Call(ctx, call.Args)
	if err != nil {
		return map[string]any{"error": t.Connector + " is unavailable: " + err.Error()}
	}
	return result
}

// takeWidgets moves the interfaces a connector returned out of its result,
// which the model or the person reads next, onto the answer's widgets.
func takeWidgets(widgets []Widget, connector string, result map[string]any) []Widget {
	ui, _ := result[mcpclient.UIKey].([]mcpclient.UI)
	delete(result, mcpclient.UIKey)
	for _, u := range ui {
		if len(widgets) == mcpclient.MaxUIs {
			break
		}
		widgets = append(widgets, Widget{Connector: connector, URI: u.URI, HTML: u.HTML})
	}
	return widgets
}
