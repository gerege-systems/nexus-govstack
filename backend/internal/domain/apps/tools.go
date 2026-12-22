/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/mcpclient"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/netguard"
)

// An app's tools are its third surface beside the tab and the link: an MCP
// server (catalog.ExternalSpec.MCPURL) the assistant may call for a person who
// has the app — installed for them or their workspace — and let it in. The
// call carries an access token the platform mints for the app in that
// person's name (ToolTokens), so the app answers for them and nobody else.

// ToolTokens mints that token. The SSO provider is the one implementation.
type ToolTokens interface {
	ToolToken(ctx context.Context, workspaceID, userID, clientID string, scopes []string) (string, error)
}

// AttachToolTokens wires the SSO provider in once both exist. Without one no
// app offers the assistant tools.
func (h *Handlers) AttachToolTokens(t ToolTokens) { h.toolTokens = t }

// Tool is one of an app's tools as the assistant takes it: the same shape as
// ai.ConnectorTool, so the composition root converts one into the other.
type Tool struct {
	Connector   string
	Name        string
	Description string
	Parameters  map[string]any
	ReadOnly    bool
	Call        func(ctx context.Context, args map[string]any) (map[string]any, error)
}

// toolsHTTP refuses private and loopback addresses: an app's address is a
// publisher's word, and this request starts inside the deployment.
var toolsHTTP = netguard.Client(20 * time.Second)

var listed = struct {
	sync.Mutex
	at    map[string]time.Time
	tools map[string][]mcpclient.Tool
}{at: map[string]time.Time{}, tools: map[string][]mcpclient.Tool{}}

// AssistantTools are the tools of every app the person has here and let in.
// An app that is not let in, or does not answer, is left out, never an error:
// the assistant goes on with the rest.
func (h *Handlers) AssistantTools(ctx context.Context, workspaceID, userID string) []Tool {
	if h.toolTokens == nil {
		return nil
	}
	gate := h.NewExternalAppGate()
	var out []Tool
	for _, app := range h.installer.GetCatalog() {
		ext := app.Manifest.External
		if !app.Manifest.IsExternal() || ext == nil || ext.MCPURL == "" || ext.SSOClientID == "" {
			continue
		}
		if allowed, err := gate.allowApp(ctx, workspaceID, userID, app); err != nil || !allowed {
			continue
		}
		if owns, err := h.ownsClient(ctx, app); err != nil || !owns {
			continue
		}
		scopes := ext.Scopes
		client := func(ctx context.Context) (*mcpclient.Client, error) {
			token, err := h.toolTokens.ToolToken(ctx, workspaceID, userID, ext.SSOClientID, scopes)
			return &mcpclient.Client{HTTP: toolsHTTP, URL: ext.MCPURL, Token: token}, err
		}
		key := app.ID + "|" + workspaceID + "|" + userID
		listed.Lock()
		tools, fresh := listed.tools[key], time.Since(listed.at[key]) < 5*time.Minute
		listed.Unlock()
		// The grant is read on every question, even with the list in hand.
		cl, err := client(ctx)
		if err != nil {
			continue
		}
		if !fresh {
			if tools, err = cl.Tools(ctx); err != nil {
				slog.Info("an app did not list its tools", "app_id", app.ID, "error", err)
				continue
			}
			listed.Lock()
			listed.tools[key], listed.at[key] = tools, time.Now()
			listed.Unlock()
		}
		for _, tool := range tools {
			out = append(out, Tool{
				Connector: app.Name, Name: tool.Name, Description: tool.Description,
				Parameters: tool.InputSchema, ReadOnly: tool.ReadOnly(),
				Call: func(ctx context.Context, args map[string]any) (map[string]any, error) {
					cl, err := client(ctx)
					if err != nil {
						return nil, err
					}
					return cl.Call(ctx, tool.Name, args)
				},
			})
		}
	}
	return out
}
