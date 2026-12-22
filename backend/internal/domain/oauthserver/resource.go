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
	"slices"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// HandleUserInfo is the OIDC UserInfo endpoint. It answers for the bearer of an
// access token that carries the openid scope, and returns only the claims the
// granted scopes cover.
func (s *SSOProvider) HandleUserInfo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="oauth2"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "a bearer access token is required")
		return
	}

	token, err := s.store.GetToken(ctx, strings.TrimSpace(header[len(prefix):]), tokenTypeAccess)
	if err != nil || token.RevokedAt != nil || time.Now().After(token.ExpiresAt) {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "the access token is not valid")
		return
	}
	if token.UserID == nil {
		writeOAuthError(w, http.StatusForbidden, "insufficient_scope",
			"this token represents a machine client, not a user")
		return
	}
	if !slices.Contains(token.Scopes, "openid") {
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="openid"`)
		writeOAuthError(w, http.StatusForbidden, "insufficient_scope", "the openid scope is required")
		return
	}
	// The account as it is now, not as it was when the token was minted. An
	// access token lives an hour and nothing revokes it when an operator
	// deactivates the account, so without this a relying party keeps reading
	// a profile the platform has already switched off. Answered as an invalid
	// token, which is what it is to the relying party: it must send the person
	// back to sign in, where the deactivation is reported properly.
	if !s.userIsActive(ctx, *token.UserID, token.WorkspaceID) {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "the access token is not valid")
		return
	}

	profile, err := s.loadUser(ctx, *token.UserID)
	if err != nil {
		slog.ErrorContext(ctx, "could not load the user for userinfo", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not load the user")
		return
	}

	claims := map[string]any{"sub": *token.UserID, "workspace_id": token.WorkspaceID}
	if slug := s.workspaceSlug(ctx, token.WorkspaceID); slug != "" {
		claims["workspace_slug"] = slug
	}
	if slices.Contains(token.Scopes, "email") {
		claims["email"] = profile.Email
		claims["email_verified"] = profile.EmailVerified
	}
	if slices.Contains(token.Scopes, "profile") {
		claims["name"] = profile.Name
	}
	// The id_token's rule, not a looser one: the Gerege number is personal
	// data, and a token granted only `openid` must not read it here when the
	// id_token from the same grant leaves it out.
	if profile.GeID != 0 && (slices.Contains(token.Scopes, "email") || slices.Contains(token.Scopes, "profile")) {
		claims["ge_id"] = profile.GeID
	}
	phoneClaims(claims, token.Scopes, profile)
	if slices.Contains(token.Scopes, "roles") {
		roles, platformAdmin := s.grantedRoles(ctx, token.WorkspaceID, *token.UserID)
		if roles == nil {
			roles = []string{}
		}
		claims["roles"] = roles
		claims["platform_admin"] = platformAdmin
	}

	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, claims)
}

// HandleIntrospect implements RFC 7662. Client authentication is required: an
// open introspection endpoint lets anyone test tokens for validity.
func (s *SSOProvider) HandleIntrospect(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed form body")
		return
	}
	caller, err := s.authenticateClient(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth2"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}

	inactive := map[string]any{"active": false}
	presented := r.PostFormValue("token")
	if presented == "" {
		httpx.JSON(w, http.StatusOK, inactive)
		return
	}

	// The hint is advisory; try the other type if it does not pan out.
	tokenType := tokenTypeAccess
	if r.PostFormValue("token_type_hint") == "refresh_token" {
		tokenType = tokenTypeRefresh
	}
	token, err := s.store.GetToken(r.Context(), presented, tokenType)
	if err != nil {
		other := tokenTypeRefresh
		if tokenType == tokenTypeRefresh {
			other = tokenTypeAccess
		}
		token, err = s.store.GetToken(r.Context(), presented, other)
	}
	// Another workspace's token is answered exactly like an unknown one
	// (RFC 7662 §4): any registered client could otherwise test tokens it found
	// for validity and read whose they are and what they may do. A confidential
	// client may introspect tokens issued to any client of its own workspace
	// — the resource server behind a workspace's SPA is the case — because
	// both registrations are that workspace's to make.
	if err != nil || token.RevokedAt != nil || time.Now().After(token.ExpiresAt) ||
		!s.mayIntrospect(r.Context(), caller, token.ClientID) {
		w.Header().Set("Cache-Control", "no-store")
		httpx.JSON(w, http.StatusOK, inactive)
		return
	}
	// A token whose account has since been deactivated is reported inactive,
	// as userinfo refuses it: a resource server asks here precisely so that it
	// does not have to keep its own copy of who is still allowed in.
	if token.UserID != nil && !s.userIsActive(r.Context(), *token.UserID, token.WorkspaceID) {
		w.Header().Set("Cache-Control", "no-store")
		httpx.JSON(w, http.StatusOK, inactive)
		return
	}

	response := map[string]any{
		"active":       true,
		"scope":        strings.Join(token.Scopes, " "),
		"client_id":    token.ClientID,
		"token_type":   "Bearer",
		"exp":          token.ExpiresAt.Unix(),
		"iss":          s.issuer,
		"workspace_id": token.WorkspaceID,
	}
	if token.UserID != nil {
		response["sub"] = *token.UserID
	} else {
		response["sub"] = token.ClientID
	}

	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, response)
}

// mayIntrospect reports whether caller may learn about a token issued to
// tokenClientID: its own tokens always; another client's only when the caller
// is confidential (it proved a secret) and both clients belong to the same
// workspace.
func (s *SSOProvider) mayIntrospect(ctx context.Context, caller *Client, tokenClientID string) bool {
	if tokenClientID == caller.ClientID {
		return true
	}
	if caller.IsPublic() {
		return false
	}
	owner, err := s.store.GetClient(ctx, tokenClientID)
	if err != nil {
		return false
	}
	return sameWorkspace(caller, owner)
}

func sameWorkspace(caller, owner *Client) bool {
	return caller.WorkspaceID != "" && caller.WorkspaceID == owner.WorkspaceID
}

// HandleRevoke implements RFC 7009, including its insistence that an unknown
// token is a success: a client cleaning up must not learn anything from the
// difference, and has nothing useful to do about it either way.
func (s *SSOProvider) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed form body")
		return
	}
	client, err := s.authenticateClient(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth2"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}

	presented := r.PostFormValue("token")
	if presented != "" {
		// Revoking a refresh token takes its descendants with it; revoking an
		// access token is just that one token.
		//
		// Either way only the caller's own token: RFC 7009 §2.1 has the server
		// check that the token was issued to the client asking, and without it
		// any registered client could sign out every other client's users with
		// a token it had merely seen. Somebody else's token is answered like an
		// unknown one.
		if token, lookupErr := s.store.GetToken(r.Context(), presented, tokenTypeRefresh); lookupErr == nil {
			if token.ClientID == client.ClientID {
				if err := s.store.RevokeFamily(r.Context(), token.ID); err != nil {
					slog.Error("failed to revoke a token family", "error", err)
				} else {
					record(r.Context(), token.WorkspaceID, "oauth2.token_revoked", map[string]any{"client_id": client.ClientID, "token_type": tokenTypeRefresh})
				}
			}
		} else if token, lookupErr := s.store.GetToken(r.Context(), presented, tokenTypeAccess); lookupErr == nil {
			if token.ClientID == client.ClientID {
				if err := s.store.RevokeToken(r.Context(), presented); err != nil {
					slog.Error("failed to revoke a token", "error", err)
				} else {
					record(r.Context(), token.WorkspaceID, "oauth2.token_revoked", map[string]any{"client_id": client.ClientID, "token_type": tokenTypeAccess})
				}
			}
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}
