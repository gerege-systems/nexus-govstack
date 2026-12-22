/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
)

// SessionResolver turns a platform session token into the signed-in user. The
// provider takes it as an interface so it depends on the session store's
// behaviour rather than on the Server that owns it.
type SessionResolver interface {
	Resolve(ctx context.Context, token string) (auth.UserClaims, error)
}

// AttachSessions wires the end-user session store into the provider. Without it
// the authorization endpoint cannot tell who is signing in, and says so rather
// than guessing.
func (s *SSOProvider) AttachSessions(sessions SessionResolver) { s.sessions = sessions }

// InstallGate answers whether a workspace may sign in to a client.
//
// It exists for external apps: a third-party platform installed from the store
// gets an OAuth2 client here, and the app gate that keeps an uninstalled
// module's routes unreachable has to keep reaching once the app in question is
// somebody else's service. Without this, any user of any workspace could sign in
// to any registered external app the moment it was published, whether or not
// their workspace had installed it — the installation would decide what
// appears in the menu and nothing else.
//
// Clients that belong to no external app — the developer portal's own, every
// first-party integration — are not the gate's business and it says so by
// answering true.
type InstallGate interface {
	AllowClient(ctx context.Context, workspaceID, userID, clientID string) (bool, error)
}

// AttachInstallGate wires the store's view of installations into the
// authorization endpoint. Without one, nothing is gated — which is the state
// this provider was in before external apps existed.
func (s *SSOProvider) AttachInstallGate(gate InstallGate) { s.installs = gate }

// allowedForWorkspace reports whether this workspace may use this client.
//
// A gate that fails is a refusal, not a bypass. The question it answers is
// whether a workspace has installed a third-party app, and answering "yes"
// because the database was unreachable would hand somebody's HR system a user
// their employer never onboarded.
func (s *SSOProvider) allowedForWorkspace(ctx context.Context, workspaceID, userID, clientID string) bool {
	if s.installs == nil {
		return true
	}
	allowed, err := s.installs.AllowClient(ctx, workspaceID, userID, clientID)
	if err != nil {
		slog.Error("could not check whether the workspace installed this app",
			"error", err, "client_id", clientID, "workspace_id", workspaceID)
		return false
	}
	return allowed
}

// authRequest is a validated /oauth2/auth query.
type authRequest struct {
	Client              *Client
	RedirectURI         string
	Scopes              []string
	State               string
	Nonce               string
	CodeChallenge       string
	CodeChallengeMethod string
	Prompt              string
}

// HandleAuthorize is the OAuth2 authorization endpoint (RFC 6749 §3.1).
//
// It is a browser endpoint, not an API: it answers with redirects. Errors that
// happen before the redirect_uri is known are shown to the user, because
// bouncing them to an unverified URI is how open redirectors are built.
func (s *SSOProvider) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()

	clientID := q.Get("client_id")
	if clientID == "" {
		s.authFailure(w, r, "invalid_request", "client_id is required")
		return
	}

	client, err := s.store.GetClient(ctx, clientID)
	if err != nil || client.Disabled {
		s.authFailure(w, r, "unauthorized_client", "unknown or disabled client")
		return
	}

	// The redirect URI must match a registered one exactly. Prefix or wildcard
	// matching is how an attacker turns a legitimate client into a delivery
	// vehicle for someone else's authorization code.
	redirectURI := q.Get("redirect_uri")
	if redirectURI == "" && len(client.RedirectURIs) == 1 {
		redirectURI = client.RedirectURIs[0]
	}
	if !slices.Contains(client.RedirectURIs, redirectURI) {
		s.authFailure(w, r, "invalid_request", "redirect_uri is not registered for this client")
		return
	}

	// From here the redirect URI is trusted, so failures go back to the client.
	state := q.Get("state")
	fail := func(code, description string) {
		redirectError(w, r, redirectURI, code, description, state)
	}

	if rt := q.Get("response_type"); rt != "code" {
		fail("unsupported_response_type", "only the authorization code flow is supported")
		return
	}
	if !slices.Contains(client.GrantTypes, "authorization_code") {
		fail("unauthorized_client", "this client is not registered for authorization_code")
		return
	}

	// PKCE is required of every client, not just public ones. That is the
	// OAuth 2.1 position: for a confidential client it costs one hash and it
	// removes code injection as a category.
	challenge := q.Get("code_challenge")
	method := q.Get("code_challenge_method")
	if challenge == "" {
		fail("invalid_request", "code_challenge is required (PKCE, RFC 7636)")
		return
	}
	if method != "S256" {
		fail("invalid_request", "code_challenge_method must be S256; plain is not accepted")
		return
	}

	scopes, err := resolveScopes(q.Get("scope"), client)
	if err != nil {
		fail("invalid_scope", err.Error())
		return
	}

	req := &authRequest{
		Client: client, RedirectURI: redirectURI, Scopes: scopes, State: state,
		Nonce: q.Get("nonce"), CodeChallenge: challenge, CodeChallengeMethod: method,
		Prompt: q.Get("prompt"),
	}

	claims, ok := s.currentUser(r)
	if !ok {
		// Not signed in: hand the browser to the platform login screen with
		// enough context to come straight back here afterwards.
		if req.Prompt == "none" {
			fail("login_required", "no active session and prompt=none was requested")
			return
		}
		http.Redirect(w, r, s.issuer+"/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}

	// Checked after the user is known, because the question is about their
	// workspace: the same client is reachable for a workspace that installed the
	// app and refused for one that did not. access_denied rather than
	// unauthorized_client — the client is fine, this user's workspace is not
	// entitled to it, and that is what RFC 6749 §4.1.2.1 calls access_denied.
	if !s.allowedForWorkspace(ctx, claims.WorkspaceID, claims.UserID, client.ClientID) {
		slog.Info("refused an authorization request: the user's workspace has not installed this app",
			"client_id", client.ClientID, "workspace_id", claims.WorkspaceID)
		fail("access_denied", "your workspace has not installed this application")
		return
	}

	// The person's own grant and the workspace's together: an administrator's
	// consent for everybody spares each member the question.
	_, granted, err := s.store.Granted(ctx, claims.WorkspaceID, claims.UserID, client.ClientID)
	needsConsent := req.Prompt == "consent" || err != nil || !isSubset(scopes, granted)
	if needsConsent {
		if req.Prompt == "none" {
			fail("consent_required", "the user has not granted these scopes")
			return
		}
		http.Redirect(w, r, s.issuer+"/oauth/consent?"+r.URL.RawQuery, http.StatusFound)
		return
	}

	code, err := s.issueAuthCode(r, req, claims)
	if err != nil {
		slog.Error("failed to issue authorization code", "error", err, "client_id", client.ClientID)
		fail("server_error", "could not issue an authorization code")
		return
	}
	redirectSuccess(w, r, redirectURI, code, state)
}

// HandleClientInfo names the application behind an authorization request, for
// the sign-in screen to show while nobody is signed in yet.
//
// A person sent here from somewhere else is being asked for credentials by a
// page they did not navigate to, and the first thing that screen has to answer
// is "who is asking". The alternative — letting /oauth2/auth pass the name
// along in the redirect to /login — would put that answer in a query parameter
// anybody can write, which is a phishing kit rather than a feature: /login?
// client_name=Bank%20of%20Somewhere would render exactly like the real thing.
// Resolving it here means the name on the screen is the one that was
// registered.
//
// Unauthenticated, because the whole point is that it is read before sign-in.
// What it discloses is a registered client's display name to somebody who
// already knows its client_id — which is not a secret, travels in every
// authorization URL, and is shown on the consent screen a moment later anyway.
// An unknown and a disabled client answer identically, so this cannot be used
// to sort real client_ids from invented ones by their error.
func (s *SSOProvider) HandleClientInfo(w http.ResponseWriter, r *http.Request) {
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	if clientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "client_id is required")
		return
	}
	client, err := s.store.GetClient(r.Context(), clientID)
	if err != nil || client.Disabled {
		writeOAuthError(w, http.StatusNotFound, "invalid_client", "unknown or disabled client")
		return
	}
	// Deliberately three fields. Everything else on a client — its redirect
	// URIs, its grants, its scopes, when its secret was rotated — is the owning
	// workspace's business and has no place on an unauthenticated endpoint.
	httpx.JSON(w, http.StatusOK, map[string]string{
		"client_id":   client.ClientID,
		"client_name": client.ClientName,
		"logo_uri":    client.LogoURI,
	})
}

// issueAuthCode mints and stores a single-use code bound to the PKCE challenge.
func (s *SSOProvider) issueAuthCode(r *http.Request, req *authRequest, claims auth.UserClaims) (string, error) {
	ctx := r.Context()
	code := generateRandomString(64)
	return code, s.store.SaveAuthCode(ctx, &AuthCode{
		CodeHash: secrethash.Hex(code),
		ClientID: req.Client.ClientID,
		// The user's workspace, not the client's: the token addresses the data
		// domain the person belongs to, which is what a resource server filters
		// by. A client registered by one workspace can sign in a user of another.
		WorkspaceID:         claims.WorkspaceID,
		UserID:              claims.UserID,
		RedirectURI:         req.RedirectURI,
		Scopes:              req.Scopes,
		CodeChallenge:       req.CodeChallenge,
		CodeChallengeMethod: req.CodeChallengeMethod,
		Nonce:               req.Nonce,
		AuthTime:            s.sessionAuthTime(r),
	}, authCodeTTL)
}

// sessionAuthTime is when the person behind this browser authenticated: their
// platform session's created_at. The id_token's auth_time used to be the moment
// the token was minted, so every refresh claimed a fresh sign-in and a relying
// party enforcing a maximum authentication age could not. Nil — and the claim
// omitted — when the session store cannot say, rather than a guess.
func (s *SSOProvider) sessionAuthTime(r *http.Request) *time.Time {
	token := auth.TokenFromRequest(r)
	if token == "" {
		return nil
	}
	at, err := s.store.SessionAuthenticatedAt(r.Context(), token)
	if err != nil {
		slog.Warn("could not read the session's authentication time", "error", err)
		return nil
	}
	return at
}

// verifyPKCE checks a code_verifier against its S256 challenge (RFC 7636 §4.6).
func verifyPKCE(verifier, challenge string) bool {
	// RFC 7636 §4.1 fixes the verifier at 43-128 characters; a short one would
	// be brute-forceable.
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

// resolveScopes narrows a request to what the client is registered for,
// defaulting to the client's full set when the request names none.
func resolveScopes(requested string, client *Client) ([]string, error) {
	// An assistant's grant is its registration's (connector.go), whatever it
	// asks for: assistants ask for scopes of their own naming.
	if strings.TrimSpace(requested) == "" || dynamicallyRegistered(client.ClientID) {
		return client.Scopes, nil
	}
	asked := strings.Fields(requested)
	for _, scope := range asked {
		if !IsSupportedScope(scope) {
			return nil, errors.New("unknown scope: " + scope)
		}
		if !slices.Contains(client.Scopes, scope) {
			return nil, errors.New("scope not registered for this client: " + scope)
		}
	}
	return asked, nil
}

func isSubset(needles, haystack []string) bool {
	for _, n := range needles {
		if !slices.Contains(haystack, n) {
			return false
		}
	}
	return true
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, v := range b {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}
