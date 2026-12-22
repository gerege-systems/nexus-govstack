/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/mcpclient"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/netguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// Connectors are other services' MCP servers a person lets the assistant use
// (/connectors): Nexus's catalogue (connector_catalog.go), signed in to
// with each service's own OAuth (connector_oauth.go), or an address of the
// person's own with an optional token. The assistant sees the tools of the
// connectors that are on and connected, and calls them (ai.UseConnectors).

// WorkConnector is one as the person sees it.
type WorkConnector struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"` // catalog | mine
	Category    string `json:"category,omitempty"`
	Auth        string `json:"auth,omitempty"` // oauth | none | desktop | token
	Name        string `json:"name"`
	Description string `json:"description"`
	URL         string `json:"url,omitempty"`
	Installed   bool   `json:"installed"`
	Connected   bool   `json:"connected"`
	Enabled     bool   `json:"enabled"`
}

// mcpHTTP reaches only the internet: an address a person typed is never
// allowed to point inside the deployment (netguard).
var mcpHTTP = netguard.Client(20 * time.Second)

type connectorRow struct {
	id, catalog, name, address string
	enabled                    bool
	token, refresh             []byte
	expires                    *time.Time
	clientID                   string
	clientSecret               []byte
	tokenEndpoint              string
}

func (s *Store) connectorRows(ctx context.Context, userID string) ([]connectorRow, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id::text, coalesce(catalog, ''), name, url, enabled, token, refresh_token, token_expires_at,
		        coalesce(client_id, ''), client_secret, coalesce(token_endpoint, '')
		   FROM registry.user_connectors WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []connectorRow
	for rows.Next() {
		var c connectorRow
		if err := rows.Scan(&c.id, &c.catalog, &c.name, &c.address, &c.enabled, &c.token, &c.refresh, &c.expires,
			&c.clientID, &c.clientSecret, &c.tokenEndpoint); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// connected: a public server needs nothing; any other needs its token.
func (c connectorRow) connected() bool {
	if d, ok := catalogConnector(c.catalog); ok && d.Auth == "none" {
		return true
	}
	return len(c.token) > 0 || c.catalog == "" && c.clientID == ""
}

func (s *Store) connectors(ctx context.Context, userID, lang string) ([]WorkConnector, error) {
	rows, err := s.connectorRows(ctx, userID)
	if err != nil {
		return nil, err
	}
	byKey := map[string]connectorRow{}
	out := []WorkConnector{}
	mine := []WorkConnector{}
	for _, c := range rows {
		if c.catalog != "" {
			byKey[c.catalog] = c
			continue
		}
		auth := "none"
		if len(c.token) > 0 {
			auth = "token"
		}
		mine = append(mine, WorkConnector{ID: c.id, Kind: "mine", Auth: auth, Name: c.name, URL: c.address,
			Installed: true, Connected: c.connected(), Enabled: c.enabled})
	}
	for _, d := range connectorCatalog {
		k := WorkConnector{ID: catalogPrefix + d.Key, Kind: "catalog", Category: d.Category, Auth: d.Auth, Name: d.Name,
			Description: d.Description, URL: d.URL}
		if lang == "en" {
			k.Description = d.DescriptionEn
		}
		if c, ok := byKey[d.Key]; ok {
			k.Installed, k.Connected, k.Enabled = true, c.connected(), c.enabled
		}
		out = append(out, k)
	}
	return append(out, mine...), nil
}

// HandleConnectors lists them (GET) or adds the person's own (POST {name, url, token}).
func (s *Store) HandleConnectors(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost {
		var req struct {
			Name  string `json:"name"`
			URL   string `json:"url"`
			Token string `json:"token"`
		}
		if httpx.DecodeLimited(r, &req, 16<<10) != nil {
			httpx.Error(w, http.StatusBadRequest, "invalid connector")
			return
		}
		req.Name, req.URL, req.Token = strings.TrimSpace(req.Name), strings.TrimSpace(req.URL), strings.TrimSpace(req.Token)
		if req.Name == "" || utf8.RuneCountInString(req.Name) > 100 || !httpsURL(req.URL) {
			workFailure(w, r, invalid("a connector needs a name and an https:// address"), "keep the connector")
			return
		}
		var sealed []byte
		if req.Token != "" {
			var err error
			if sealed, err = security.Seal([]byte(req.Token)); err != nil {
				workFailure(w, r, invalid("this deployment cannot keep a token: INTEGRATION_ENCRYPTION_KEY is not set"), "keep the connector")
				return
			}
		}
		var id string
		// At most ownConnectors a person: each is asked for its tools on
		// every question, so the number is the cost of every answer.
		err := s.db.QueryRow(r.Context(),
			`INSERT INTO registry.user_connectors (user_id, name, url, token)
			 SELECT $1, $2, $3, $4
			  WHERE (SELECT count(*) FROM registry.user_connectors WHERE user_id = $1) < $5
			 RETURNING id::text`,
			userID, req.Name, req.URL, sealed, ownConnectors).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.ErrorCode(w, http.StatusConflict, "too_many_connectors", "a person keeps at most 20 connectors of their own")
			return
		}
		if err != nil {
			workFailure(w, r, err, "keep the connector")
			return
		}
		httpx.JSON(w, http.StatusCreated, map[string]string{"id": id})
		return
	}
	list, err := s.connectors(r.Context(), userID, r.URL.Query().Get("lang"))
	if err != nil {
		workFailure(w, r, err, "read the connectors")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": list})
}

// ownConnectors is how many connectors of their own a person may keep.
const ownConnectors = 20

// toolsPerConnector and toolsInAll bound what the assistant is offered: a
// server's tool list is its own word, and every tool is sent with every question.
const (
	toolsPerConnector = 64
	toolsInAll        = 160
)

func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && len(raw) <= 500
}

// HandleConnector switches one on or off (PATCH {enabled}) or removes it
// (DELETE). A catalogue connector is addressed as catalog:<key>.
func (s *Store) HandleConnector(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	id, err := url.PathUnescape(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	where, arg := "id = $2", any(id)
	if key, found := strings.CutPrefix(id, catalogPrefix); found {
		where, arg = "catalog = $2", key
	} else if uuid.Validate(id) != nil {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method == http.MethodDelete {
		if _, err := s.db.Exec(r.Context(), `DELETE FROM registry.user_connectors WHERE user_id = $1 AND `+where, userID, arg); err != nil {
			workFailure(w, r, err, "remove the connector")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if httpx.DecodeLimited(r, &req, 4<<10) != nil || req.Enabled == nil {
		httpx.Error(w, http.StatusBadRequest, "a connector can only be switched on or off")
		return
	}
	tag, err := s.db.Exec(r.Context(), `UPDATE registry.user_connectors SET enabled = $3 WHERE user_id = $1 AND `+where, userID, arg, *req.Enabled)
	if err == nil && tag.RowsAffected() == 0 {
		err = pgx.ErrNoRows
	}
	if err != nil {
		workFailure(w, r, err, "switch the connector")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleConnect installs a catalogue connector (POST catalog:<key>/connect
// {redirect}). A public one is ready at once; an OAuth one answers the
// address to send the person to.
func (s *Store) HandleConnect(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	id, _ := url.PathUnescape(chi.URLParam(r, "id"))
	key, _ := strings.CutPrefix(id, catalogPrefix)
	d, known := catalogConnector(key)
	if !known || d.Auth == "desktop" {
		httpx.Error(w, http.StatusNotFound, "not a connector that can be connected here")
		return
	}
	if d.Auth == "none" {
		if _, err := s.db.Exec(r.Context(),
			`INSERT INTO registry.user_connectors (user_id, catalog, name, url) VALUES ($1, $2, $3, $4)
			 ON CONFLICT (user_id, catalog) DO UPDATE SET enabled = true`, userID, d.Key, d.Name, d.URL); err != nil {
			workFailure(w, r, err, "connect")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]string{"status": "connected"})
		return
	}
	var req struct {
		Redirect string `json:"redirect"`
	}
	if httpx.DecodeLimited(r, &req, 4<<10) != nil || !callbackAllowed(req.Redirect) {
		httpx.Error(w, http.StatusBadRequest, "the return address is not this deployment's")
		return
	}
	address, err := s.startOAuth(r.Context(), userID, d, req.Redirect)
	if err != nil {
		slog.Warn("could not start a connector's sign-in", "connector", d.Key, "error", err)
		// The cause is the remote server's or the network's own words: logged
		// above, not sent.
		workFailure(w, r, invalid("%s could not be reached to sign in", d.Name), "connect")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"authorization_url": address})
}

// HandleConnectCallback finishes a sign-in (POST {state, code}).
func (s *Store) HandleConnectCallback(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	var req struct {
		State string `json:"state"`
		Code  string `json:"code"`
	}
	if httpx.DecodeLimited(r, &req, 16<<10) != nil || req.State == "" || req.Code == "" {
		httpx.Error(w, http.StatusBadRequest, "invalid sign-in answer")
		return
	}
	name, err := s.finishOAuth(r.Context(), userID, req.State, req.Code)
	if err != nil {
		slog.Warn("could not finish a connector's sign-in", "error", err)
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.Error(w, http.StatusNotFound, "no sign-in is waiting for this answer")
			return
		}
		workFailure(w, r, invalid("the sign-in did not complete"), "connect")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"name": name})
}

// callbackAllowed: the sign-in returns only to this deployment's own page for it.
func callbackAllowed(raw string) bool {
	origin, found := strings.CutSuffix(raw, "/connectors/callback")
	if !found {
		return false
	}
	for _, allowed := range strings.Split(allowedOrigins(), ",") {
		if strings.TrimSpace(allowed) == origin && origin != "" {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// The assistant's side.

type toolCache struct {
	at    time.Time
	tools []mcpclient.Tool
}

var (
	toolsMu   sync.Mutex
	toolsSeen = map[string]toolCache{} // connector id → its tools, for a few minutes
)

// ConnectorTool is one tool of a connector, as the assistant takes it
// (ai.ConnectorTool; the server converts, so this package need not import ai).
type ConnectorTool struct {
	Connector   string
	Name        string
	Description string
	Parameters  map[string]any
	// ReadOnly is the server's word that the tool changes nothing
	// (mcpclient.Tool.ReadOnly); every other tool waits for the person's
	// confirmation before it runs.
	ReadOnly bool
	Call     func(ctx context.Context, args map[string]any) (map[string]any, error)
}

// AssistantConnectors are the tools of this person's connectors that are on
// and connected (ai.UseConnectors). A connector that does not answer is left
// out, not fatal: the assistant works with what it has.
func (s *Store) AssistantConnectors(ctx context.Context, userID string) []ConnectorTool {
	rows, err := s.connectorRows(ctx, userID)
	if err != nil {
		return nil
	}
	var out []ConnectorTool
	for _, c := range rows {
		if !c.enabled || !c.connected() {
			continue
		}
		c := c
		client := func(ctx context.Context) (*mcpclient.Client, error) {
			token, err := s.accessToken(ctx, userID, c)
			return &mcpclient.Client{HTTP: mcpHTTP, URL: c.address, Token: token}, err
		}
		toolsMu.Lock()
		cached, fresh := toolsSeen[c.id]
		toolsMu.Unlock()
		if !fresh || time.Since(cached.at) > 5*time.Minute {
			cl, err := client(ctx)
			if err == nil {
				cached.tools, err = cl.Tools(ctx)
			}
			if err != nil {
				slog.Info("a connector did not list its tools", "connector", c.name, "error", err)
				continue
			}
			if len(cached.tools) > toolsPerConnector {
				cached.tools = cached.tools[:toolsPerConnector]
			}
			cached.at = time.Now()
			toolsMu.Lock()
			// What is older than its use is dropped as it goes: a removed
			// connector's tools do not stay for the life of the process.
			for id, seen := range toolsSeen {
				if time.Since(seen.at) > 5*time.Minute {
					delete(toolsSeen, id)
				}
			}
			toolsSeen[c.id] = cached
			toolsMu.Unlock()
		}
		for _, tool := range cached.tools {
			if len(out) >= toolsInAll {
				break
			}
			tool := tool
			out = append(out, ConnectorTool{
				Connector:   c.name,
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.InputSchema,
				ReadOnly:    tool.ReadOnly(),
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
