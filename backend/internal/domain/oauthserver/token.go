/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/secrethash"
)

// HandleTokenEndpoint implements RFC 6749 §3.2 for the three supported grants.
func (s *SSOProvider) HandleTokenEndpoint(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "malformed form body")
		return
	}

	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		s.grantAuthorizationCode(w, r)
	case "refresh_token":
		s.grantRefreshToken(w, r)
	case "client_credentials":
		s.grantClientCredentials(w, r)
	case "":
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "grant_type is required")
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type",
			"supported grants are "+strings.Join(SupportedGrantTypes, ", "))
	}
}

// authenticateClient resolves the caller of the token endpoint.
//
// Confidential clients present a secret, by Basic auth or in the body. Public
// clients present only a client_id and are held up by PKCE instead — so this
// deliberately accepts a secretless public client, and equally deliberately
// refuses a secretless confidential one.
func (s *SSOProvider) authenticateClient(r *http.Request) (*Client, error) {
	clientID, clientSecret, hasBasic := r.BasicAuth()
	if hasBasic {
		// RFC 6749 §2.3.1 has the client form-urlencode both halves before
		// base64ing them, so a conformant client's secret arrives escaped and
		// has to be unescaped to match what was registered. A value that does
		// not decode is used as it stands: that is a client which skipped the
		// encoding, and refusing it here would be refusing the credential over
		// a disagreement about transport rather than about the secret.
		clientID = unescapeCredential(clientID)
		clientSecret = unescapeCredential(clientSecret)
	} else {
		clientID = r.PostFormValue("client_id")
		clientSecret = r.PostFormValue("client_secret")
	}
	if clientID == "" {
		return nil, ErrInvalidClient
	}

	client, err := s.store.GetClient(r.Context(), clientID)
	if err != nil || client.Disabled {
		return nil, ErrInvalidClient
	}

	if client.IsPublic() {
		if clientSecret != "" {
			// A public client has no secret to present; something is confused
			// about its own registration.
			return nil, ErrInvalidClient
		}
		return client, nil
	}
	return s.store.VerifyClientSecret(r.Context(), clientID, clientSecret)
}

func unescapeCredential(value string) string {
	decoded, err := url.QueryUnescape(value)
	if err != nil {
		return value
	}
	return decoded
}

func (s *SSOProvider) grantAuthorizationCode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	client, err := s.authenticateClient(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth2"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}

	code := r.PostFormValue("code")
	if code == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code is required")
		return
	}

	codeHash := secrethash.Hex(code)
	authCode, err := s.store.ConsumeAuthCode(ctx, codeHash)
	if errors.Is(err, ErrCodeReplayed) {
		// A code offered twice means one of the two presenters stole it. There
		// is no way to tell which, so everything minted from it dies.
		if revokeErr := s.store.RevokeByAuthCode(ctx, codeHash); revokeErr != nil {
			slog.Error("failed to revoke tokens from a replayed code", "error", revokeErr)
		}
		slog.Warn("authorization code replayed", "client_id", client.ClientID)
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code already used")
		return
	}
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "unknown or expired authorization code")
		return
	}

	if authCode.ClientID != client.ClientID {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "the code was issued to another client")
		return
	}
	// RFC 6749 §4.1.3: the redirect_uri presented here must be the one the code
	// was bound to, not merely one the client registered.
	if r.PostFormValue("redirect_uri") != authCode.RedirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri does not match the authorization request")
		return
	}

	verifier := r.PostFormValue("code_verifier")
	if !verifyPKCE(verifier, authCode.CodeChallenge) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "code_verifier does not match the code_challenge")
		return
	}
	// The person and their consent as they are now, not as they were when the
	// code was issued: an account switched off, or a consent taken back, since
	// then ended the tokens and must not have new ones minted.
	active, err := s.store.UserIsActive(ctx, authCode.UserID, authCode.WorkspaceID)
	if err != nil {
		slog.Error("could not read the account behind an authorization code", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not issue a token")
		return
	}
	if !active {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "the account this grant belongs to is not active")
		return
	}
	_, granted, err := s.store.Granted(ctx, authCode.WorkspaceID, authCode.UserID, client.ClientID)
	if err != nil {
		slog.Error("could not read the consent behind an authorization code", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not issue a token")
		return
	}
	if !isSubset(authCode.Scopes, granted) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "the consent this grant rests on was withdrawn")
		return
	}

	s.store.TouchClient(ctx, client.ClientID)
	s.issueTokenSet(w, r, client, authCode.WorkspaceID, &authCode.UserID, authCode.Scopes, authCode.Nonce, &codeHash, nil, authCode.AuthTime)
}

func (s *SSOProvider) grantRefreshToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	client, err := s.authenticateClient(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth2"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}
	// The registration is checked before the token is even looked up, as the
	// other two grants check theirs. A client registered without
	// refresh_token is never minted one (newTokenSet), so a refresh token it
	// presents was issued before its grants were narrowed — and narrowing the
	// registration is meant to end exactly that standing grant.
	if !slices.Contains(client.GrantTypes, "refresh_token") {
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client",
			"this client is not registered for refresh_token")
		return
	}

	presented := r.PostFormValue("refresh_token")
	if presented == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
		return
	}

	token, err := s.store.GetToken(ctx, presented, tokenTypeRefresh)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
		return
	}
	if token.ClientID != client.ClientID {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token was issued to another client")
		return
	}

	// Rotation means a live refresh token is used exactly once. Seeing a
	// revoked one again is the signature of a stolen copy being replayed, so
	// the whole lineage goes — including the token the thief's victim holds,
	// which is the point: the grant is over, both parties re-authenticate.
	if token.RevokedAt != nil {
		slog.Warn("revoked refresh token replayed; revoking the family",
			"client_id", client.ClientID, "token_id", token.ID)
		if revokeErr := s.store.RevokeFamily(ctx, token.ID); revokeErr != nil {
			slog.Error("failed to revoke a refresh token family", "error", revokeErr)
		}
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh token has been revoked")
		return
	}
	if time.Now().After(token.ExpiresAt) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh token has expired")
		return
	}
	// The person behind the grant, as they are now rather than as they were
	// when it was issued. A refresh chain lasts thirty days and rotation keeps
	// it alive indefinitely, so an account an operator has since deactivated
	// (registry.users.active) or that no longer exists must not go on minting
	// access tokens through it. The family is revoked, not only refused: the
	// grant ended when the account did, and reactivating the account is not
	// somebody deciding to hand this client its tokens back.
	if token.UserID != nil {
		active, err := s.store.UserIsActive(ctx, *token.UserID, token.WorkspaceID)
		if err != nil {
			slog.Error("could not read the account behind a refresh token", "error", err)
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not issue a token")
			return
		}
		if !active {
			if revokeErr := s.store.RevokeFamily(ctx, token.ID); revokeErr != nil {
				slog.Error("failed to revoke a refresh token family", "error", revokeErr)
			}
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "the account this grant belongs to is not active")
			return
		}
	}

	// A refresh may narrow the scope set but never widen it (RFC 6749 §6).
	scopes := token.Scopes
	if requested := r.PostFormValue("scope"); requested != "" {
		narrowed := strings.Fields(requested)
		if !isSubset(narrowed, token.Scopes) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_scope",
				"a refresh cannot widen the granted scope")
			return
		}
		scopes = narrowed
	}

	// The old token is retired and its successors stored in one transaction:
	// a failed save leaves the old token live rather than leaving the client
	// with nothing. Only the request that retires it gets new tokens; a
	// concurrent refresh with the same token loses here and is handled as the
	// replay it is — which means a client must not refresh the same token from
	// two places at once (two tabs), or the family is revoked.
	now := time.Now()
	minted := s.newTokenSet(client, token.WorkspaceID, token.UserID, scopes, nil, &token.ID, token.AuthTime, now)
	retired, err := s.store.RotateRefreshToken(ctx, token.ID, minted.accessRow, minted.refreshRow)
	if err != nil {
		slog.Error("failed to rotate a refresh token", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not issue a token")
		return
	}
	if !retired {
		slog.Warn("refresh token raced or replayed; revoking the family",
			"client_id", client.ClientID, "token_id", token.ID)
		if revokeErr := s.store.RevokeFamily(ctx, token.ID); revokeErr != nil {
			slog.Error("failed to revoke a refresh token family", "error", revokeErr)
		}
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh token has been revoked")
		return
	}
	s.store.TouchClient(ctx, client.ClientID)
	s.respondTokenSet(w, r, client, token.WorkspaceID, token.UserID, scopes, "", token.AuthTime, now, minted)
}

func (s *SSOProvider) grantClientCredentials(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	client, err := s.authenticateClient(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="oauth2"`)
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}
	if client.IsPublic() {
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client",
			"a public client cannot use client_credentials: it has no secret to prove with")
		return
	}
	if !slices.Contains(client.GrantTypes, "client_credentials") {
		writeOAuthError(w, http.StatusBadRequest, "unauthorized_client",
			"this client is not registered for client_credentials")
		return
	}

	// There is no user in this grant, so identity scopes are meaningless and
	// asking for them is a sign the caller picked the wrong flow.
	scopes, err := resolveScopes(r.PostFormValue("scope"), client)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_scope", err.Error())
		return
	}
	scopes = slices.DeleteFunc(scopes, func(s string) bool {
		return s == "openid" || s == "offline_access"
	})

	s.store.TouchClient(ctx, client.ClientID)
	s.issueTokenSet(w, r, client, client.WorkspaceID, nil, scopes, "", nil, nil, nil)
}

// mintedTokenSet is a token set generated but not yet answered: the plaintext
// values for the response and the rows to store.
type mintedTokenSet struct {
	access     string
	accessRow  *Token
	refresh    string
	refreshRow *Token // nil when the grant carries no offline_access
}

// newTokenSet generates the access token and, when offline_access is granted to
// a user, the refresh token. Nothing is stored.
func (s *SSOProvider) newTokenSet(client *Client, workspaceID string, userID *string, scopes []string,
	authCodeHash *string, parentID *string, authTime *time.Time, now time.Time) mintedTokenSet {

	var m mintedTokenSet
	m.access = "gat_" + generateRandomString(48)
	m.accessRow = &Token{
		TokenHash: secrethash.Hex(m.access), TokenType: tokenTypeAccess,
		ClientID: client.ClientID, WorkspaceID: workspaceID, UserID: userID, Scopes: scopes,
		ParentID: parentID, AuthCodeHash: authCodeHash, AuthTime: authTime,
		ExpiresAt: now.Add(accessTokenTTL),
	}
	// offline_access is what turns a sign-in into a standing grant, so it is
	// what gates the refresh token rather than issuing one unconditionally.
	// The client's registration gates it too: a client without the
	// refresh_token grant cannot exercise one (grantRefreshToken refuses it),
	// so minting one would hand it a credential it can only lose.
	if userID != nil && slices.Contains(scopes, "offline_access") &&
		slices.Contains(client.GrantTypes, "refresh_token") {
		m.refresh = "grt_" + generateRandomString(48)
		m.refreshRow = &Token{
			TokenHash: secrethash.Hex(m.refresh), TokenType: tokenTypeRefresh,
			ClientID: client.ClientID, WorkspaceID: workspaceID, UserID: userID, Scopes: scopes,
			ParentID: parentID, AuthCodeHash: authCodeHash, AuthTime: authTime,
			ExpiresAt: now.Add(refreshTokenTTL),
		}
	}
	return m
}

// issueTokenSet mints the access token, and the id_token and refresh token when
// the granted scopes call for them.
func (s *SSOProvider) issueTokenSet(w http.ResponseWriter, r *http.Request, client *Client,
	workspaceID string, userID *string, scopes []string, nonce string,
	authCodeHash *string, parentID *string, authTime *time.Time) {

	ctx := r.Context()
	now := time.Now()
	minted := s.newTokenSet(client, workspaceID, userID, scopes, authCodeHash, parentID, authTime, now)

	if _, err := s.store.SaveToken(ctx, minted.accessRow); err != nil {
		slog.Error("failed to store an access token", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "could not issue a token")
		return
	}
	if minted.refreshRow != nil {
		if _, err := s.store.SaveToken(ctx, minted.refreshRow); err != nil {
			slog.Error("failed to store a refresh token", "error", err)
			minted.refresh, minted.refreshRow = "", nil
		}
	}
	s.respondTokenSet(w, r, client, workspaceID, userID, scopes, nonce, authTime, now, minted)
}

// respondTokenSet answers with a token set that has been stored.
func (s *SSOProvider) respondTokenSet(w http.ResponseWriter, r *http.Request, client *Client,
	workspaceID string, userID *string, scopes []string, nonce string, authTime *time.Time,
	now time.Time, minted mintedTokenSet) {

	response := map[string]any{
		"access_token": minted.access,
		"token_type":   "Bearer",
		"expires_in":   int(accessTokenTTL.Seconds()),
		"scope":        strings.Join(scopes, " "),
	}
	if minted.refresh != "" {
		response["refresh_token"] = minted.refresh
	}

	if userID != nil && slices.Contains(scopes, "openid") {
		idToken, err := s.mintIDToken(r.Context(), client, workspaceID, *userID, scopes, nonce, now, authTime)
		if err != nil {
			slog.Error("failed to mint an id_token", "error", err)
		} else {
			response["id_token"] = idToken
		}
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	httpx.JSON(w, http.StatusOK, response)
}
