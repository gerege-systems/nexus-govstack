/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// ConsentPrompt is what the consent screen renders.
type ConsentPrompt struct {
	ClientID    string  `json:"client_id"`
	ClientName  string  `json:"client_name"`
	ClientURI   string  `json:"client_uri,omitempty"`
	LogoURI     string  `json:"logo_uri,omitempty"`
	RedirectURI string  `json:"redirect_uri"`
	Scopes      []Scope `json:"scopes"`
	// UserName and UserEmail say who is about to grant, so a person signed in
	// as the wrong account notices before allowing.
	UserName  string `json:"user_name,omitempty"`
	UserEmail string `json:"user_email,omitempty"`
	// AlreadyGranted lists scopes the user approved before, so the screen can
	// present a widening grant as what it is rather than as a fresh one.
	AlreadyGranted []string `json:"already_granted"`
	// DynamicallyRegistered is true for a client that registered itself
	// (POST /oauth2/register) — an AI assistant nobody at this deployment
	// vetted, whose name is whatever it said it was. The screen says so beside
	// the name. Always present: false is an answer, not a missing field.
	DynamicallyRegistered bool `json:"dynamically_registered"`
}

// HandleConsentPrompt describes a pending authorization for the consent screen.
// It re-validates the query from scratch: the frontend is a renderer here, not
// a source of truth.
func (s *SSOProvider) HandleConsentPrompt(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.currentUser(r)
	if !ok {
		writeOAuthError(w, http.StatusUnauthorized, "login_required", "sign in first")
		return
	}

	req, oerr := s.parseConsentQuery(r.Context(), r.URL.Query())
	if oerr != nil {
		writeOAuthError(w, http.StatusBadRequest, oerr.Code, oerr.Description)
		return
	}

	// The consent screen describes a grant that is about to be made, so it is
	// held to the same rule as the endpoint that redirected here.
	if !s.allowedForWorkspace(r.Context(), claims.WorkspaceID, claims.UserID, req.Client.ClientID) {
		writeOAuthError(w, http.StatusForbidden, "access_denied",
			"your workspace has not installed this application")
		return
	}

	// A user who has granted nothing leaves this nil, and a nil slice is sent
	// as `null` rather than `[]` — which the consent screen then asks whether
	// it includes each scope. Every first consent for a client is that case.
	_, granted, _ := s.store.Granted(r.Context(), claims.WorkspaceID, claims.UserID, req.Client.ClientID)

	prompt := ConsentPrompt{
		ClientID: req.Client.ClientID, ClientName: req.Client.ClientName,
		ClientURI: req.Client.ClientURI, LogoURI: req.Client.LogoURI,
		RedirectURI: req.RedirectURI, AlreadyGranted: list(granted),
		UserName: claims.Name, UserEmail: claims.Email,
		Scopes:                make([]Scope, 0, len(req.Scopes)),
		DynamicallyRegistered: dynamicallyRegistered(req.Client.ClientID),
	}
	for _, name := range req.Scopes {
		if scope, found := LookupScope(name); found {
			prompt.Scopes = append(prompt.Scopes, scope)
		}
	}
	httpx.JSON(w, http.StatusOK, prompt)
}

// HandleConsentDecision records an approval or refusal and returns the URL the
// browser should be sent to. Everything is re-validated server-side.
func (s *SSOProvider) HandleConsentDecision(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims, ok := s.currentUser(r)
	if !ok {
		writeOAuthError(w, http.StatusUnauthorized, "login_required", "sign in first")
		return
	}

	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed form body")
		return
	}

	req, oerr := s.parseConsentQuery(ctx, r.PostForm)
	if oerr != nil {
		writeOAuthError(w, http.StatusBadRequest, oerr.Code, oerr.Description)
		return
	}

	// This endpoint mints a code of its own, so the gate at /oauth2/auth is not
	// enough: a browser can post here directly, and everything else about this
	// request is re-validated from scratch for the same reason.
	if !s.allowedForWorkspace(ctx, claims.WorkspaceID, claims.UserID, req.Client.ClientID) {
		httpx.JSON(w, http.StatusOK, map[string]string{
			"redirect_to": errorRedirectURL(req.RedirectURI, "access_denied",
				"your workspace has not installed this application", req.State),
		})
		return
	}

	if r.PostFormValue("approved") != "true" {
		httpx.JSON(w, http.StatusOK, map[string]string{
			"redirect_to": errorRedirectURL(req.RedirectURI, "access_denied",
				"the user refused the request", req.State),
		})
		return
	}

	// Merge with anything granted earlier so approving a narrow request does
	// not silently withdraw a wider standing grant.
	granted, _ := s.store.GetConsent(ctx, claims.WorkspaceID, claims.UserID, req.Client.ClientID)
	if err := s.store.SaveConsent(ctx, claims.WorkspaceID, claims.UserID, req.Client.ClientID,
		union(granted, req.Scopes)); err != nil {
		slog.Error("failed to record consent", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not record consent")
		return
	}
	record(ctx, claims.WorkspaceID, "oauth2.consent_granted", map[string]any{"client_id": req.Client.ClientID, "scopes": req.Scopes})

	code, err := s.issueAuthCode(r, req, claims)
	if err != nil {
		slog.Error("failed to issue authorization code", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not issue a code")
		return
	}

	target, _ := url.Parse(req.RedirectURI)
	query := target.Query()
	query.Set("code", code)
	if req.State != "" {
		query.Set("state", req.State)
	}
	target.RawQuery = query.Encode()
	httpx.JSON(w, http.StatusOK, map[string]string{"redirect_to": target.String()})
}

// oauthError is a code/description pair destined for the client. It is a
// carrier, not an error value: callers render Code and Description into an
// RFC 6749 §5.2 body rather than wrapping or unwrapping it.
type oauthError struct {
	Code        string
	Description string
}

// parseConsentQuery validates the subset of the authorization request that the
// consent screen round-trips.
func (s *SSOProvider) parseConsentQuery(ctx context.Context, values url.Values) (*authRequest, *oauthError) {
	// The client is read on the platform path, off the signed-in user's workspace.
	// A client belongs to the workspace that registered it, and issueAuthCode
	// below says why that is not the workspace signing in: one workspace's
	// client signs in another workspace's users, which is what federating a
	// separate deployment means. /oauth2/auth is unauthenticated and so already
	// reads it this way; these two endpoints sit behind the session middleware,
	// where row-level security scopes every read to the caller's workspace and hid
	// every client but their own — a first consent to somebody else's client
	// answered "unknown or disabled client" and no sign-in ever completed.
	client, err := s.store.GetClient(nexus.WithoutWorkspace(ctx), values.Get("client_id"))
	if err != nil || client.Disabled {
		return nil, &oauthError{"unauthorized_client", "unknown or disabled client"}
	}

	redirectURI := values.Get("redirect_uri")
	if redirectURI == "" && len(client.RedirectURIs) == 1 {
		redirectURI = client.RedirectURIs[0]
	}
	if !slices.Contains(client.RedirectURIs, redirectURI) {
		return nil, &oauthError{"invalid_request", "redirect_uri is not registered for this client"}
	}

	challenge := values.Get("code_challenge")
	if challenge == "" || values.Get("code_challenge_method") != "S256" {
		return nil, &oauthError{"invalid_request", "a S256 code_challenge is required"}
	}

	scopes, err := resolveScopes(values.Get("scope"), client)
	if err != nil {
		return nil, &oauthError{"invalid_scope", err.Error()}
	}

	return &authRequest{
		Client: client, RedirectURI: redirectURI, Scopes: scopes,
		State: values.Get("state"), Nonce: values.Get("nonce"),
		CodeChallenge: challenge, CodeChallengeMethod: "S256",
	}, nil
}
