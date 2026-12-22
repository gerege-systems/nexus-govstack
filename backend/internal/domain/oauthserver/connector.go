/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// AI assistants as OAuth clients: Claude, ChatGPT and Gemini reach a person's
// Nexus through the MCP endpoint (internal/domain/me/received.go), and
// they register themselves first — dynamic client registration (RFC 7591) is
// how an MCP client meets a server it has never seen.
//
// Registration is open, so what a registration can be is narrow:
//
//   - It returns codes only to an assistant's own callback (connectorRedirectHosts)
//     or to the loopback, where a command-line assistant (Gemini CLI, Claude
//     Code) listens. A client registered here cannot send a code anywhere an
//     attacker reads it.
//   - Its grant is fixed (connectorScopes): sending into the person's own
//     space and staying connected. No workspace data, whatever it asks for.
//   - The person still signs in and consents on this platform's own screen.

// ScopeSend lets an assistant put things into the person's Nexus.
const ScopeSend = "nexus.send"

// connectorPrefix marks a client that registered itself as an assistant.
const connectorPrefix = "mcp_"

// dynamicallyRegistered reports whether a client registered itself through
// /oauth2/register rather than being registered by somebody signed in. The
// prefix is the mark: HandleRegister is the only code that mints it, and the
// developer portal's ids start "app_".
func dynamicallyRegistered(clientID string) bool {
	return strings.HasPrefix(clientID, connectorPrefix)
}

// ConnectorUnusedRetention is how long an assistant's registration may sit
// without ever having been used before the janitor removes it
// (Store.DeleteUnusedConnectors). Registration is open and each call writes a
// row; an assistant that registered and never brought anybody back to consent
// is a row nothing refers to. Thirty days is far longer than any assistant
// takes between registering and sending its user here — the two are seconds
// apart — and an assistant whose registration is gone registers again.
const ConnectorUnusedRetention = 30 * 24 * time.Hour

var connectorScopes = []string{"openid", "profile", "offline_access", ScopeSend}

// connectorRedirectHosts are the assistants' own OAuth callbacks' hosts:
// claude.ai/api/mcp/auth_callback, chatgpt.com/connector_platform_oauth_redirect,
// and the Gemini app's oauth-redirect.googleusercontent.com/r/… (Google's
// connected-apps OAuth guide lists /r/* and /a/* there).
var connectorRedirectHosts = []string{"claude.ai", "claude.com", "chatgpt.com", "chat.openai.com",
	"oauth-redirect.googleusercontent.com", "oauth-redirect-sandbox.googleusercontent.com"}

func connectorRedirectOK(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" {
		return false
	}
	host := u.Hostname()
	if u.Scheme == "http" {
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return u.Scheme == "https" && slices.Contains(connectorRedirectHosts, host)
}

// registrationOpen reports whether assistants may register themselves on this
// deployment (settings.AssistantRegistration; on unless an operator says no).
func registrationOpen() bool { return settings.Bool(settings.AssistantRegistration) }

// HandleRegister is the dynamic client registration endpoint (RFC 7591) for
// assistants.
//
// One row per registration: the registration budget (ratelimit.go) bounds the
// rate, the janitor removes the ones never used (ConnectorUnusedRetention), and
// an operator can close the endpoint altogether (registrationOpen).
func (s *SSOProvider) HandleRegister(w http.ResponseWriter, r *http.Request) {
	// Closed by the operator. RFC 7591 names no error for a server that does
	// not take registrations, so this is RFC 6749's access_denied in the same
	// JSON shape: the request was understood and is refused. Discovery stops
	// advertising the endpoint at the same moment (HandleOIDCDiscovery).
	if !registrationOpen() {
		writeOAuthError(w, http.StatusForbidden, "access_denied",
			"dynamic client registration is turned off on this deployment")
		return
	}
	var req struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "the body is not a JSON client description")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", "one to ten redirect_uris are required")
		return
	}
	// An assistant may list more callbacks than it uses (Gemini sends its
	// sandbox's beside its own): the ones allowed are registered, the rest
	// dropped — RFC 7591 lets the server change the metadata and answers
	// with what it kept. None allowed is a refusal.
	var allowed []string
	for _, uri := range req.RedirectURIs {
		if connectorRedirectOK(uri) {
			allowed = append(allowed, uri)
		} else {
			slog.Info("an assistant's registration named a callback that is not allowed", "redirect_uri", uri)
		}
	}
	if len(allowed) == 0 {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri",
			"only an AI assistant's own callback or the loopback may be registered here: "+req.RedirectURIs[0])
		return
	}
	req.RedirectURIs = allowed
	method := req.AuthMethod
	if method == "" {
		method = "client_secret_basic" // RFC 7591 §2's default
	}
	if !slices.Contains([]string{"none", "client_secret_basic", "client_secret_post"}, method) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		u, _ := url.Parse(req.RedirectURIs[0])
		name = u.Hostname()
	}
	for utf8.RuneCountInString(name) > 100 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}

	// The clients table names an owning workspace; an assistant's belongs
	// to the deployment, so to its developer workspace (migration 00195).
	var workspaceID string
	if err := s.store.db.QueryRow(r.Context(),
		`SELECT id::text FROM registry.workspaces WHERE root`).
		Scan(&workspaceID); err != nil {
		writeOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "this deployment is not set up yet")
		return
	}

	client := &Client{
		WorkspaceID:  workspaceID,
		ClientID:     connectorPrefix + generateRandomString(24),
		ClientName:   name,
		ClientType:   clientTypePublic,
		RedirectURIs: req.RedirectURIs,
		GrantTypes:   []string{"authorization_code", "refresh_token"},
		Scopes:       connectorScopes,
	}
	secret, hash := "", ""
	if method != "none" {
		client.ClientType = clientTypeConfidential
		secret = generateRandomString(48)
		hash = secrethash.Hex(secret)
	}
	if _, err := s.store.CreateClient(r.Context(), client, hash, ""); err != nil {
		slog.Error("could not register an assistant", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not register the client")
		return
	}
	out := map[string]any{
		"client_id":                  client.ClientID,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                client.ClientName,
		"redirect_uris":              client.RedirectURIs,
		"grant_types":                client.GrantTypes,
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": method,
		"scope":                      strings.Join(client.Scopes, " "),
	}
	if secret != "" {
		out["client_secret"] = secret
		out["client_secret_expires_at"] = 0
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusCreated, out)
}

// ConnectorUser answers for the bearer of an access token that may send into
// a person's Nexus: whose it is, and the name of the assistant holding it.
func (s *SSOProvider) ConnectorUser(ctx context.Context, raw string) (userID, assistant string, ok bool) {
	t, err := s.store.GetToken(ctx, raw, tokenTypeAccess)
	if err != nil || t.RevokedAt != nil || time.Now().After(t.ExpiresAt) || t.UserID == nil ||
		!slices.Contains(t.Scopes, ScopeSend) || !s.userIsActive(ctx, *t.UserID, t.WorkspaceID) {
		return "", "", false
	}
	assistant = t.ClientID
	if c, err := s.store.GetClient(ctx, t.ClientID); err == nil {
		assistant = c.ClientName
	}
	return *t.UserID, assistant, true
}
