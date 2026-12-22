/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"log/slog"
	"net/http"
	"net/url"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// currentUser resolves the platform session behind a browser request.
func (s *SSOProvider) currentUser(r *http.Request) (auth.UserClaims, bool) {
	if s.sessions == nil {
		return auth.UserClaims{}, false
	}
	token := auth.TokenFromRequest(r)
	if token == "" {
		return auth.UserClaims{}, false
	}
	claims, err := s.sessions.Resolve(r.Context(), token)
	if err != nil {
		return auth.UserClaims{}, false
	}
	return claims, true
}

// authFailure reports a problem that happened before a redirect_uri could be
// trusted. It renders instead of redirecting, on purpose.
func (s *SSOProvider) authFailure(w http.ResponseWriter, r *http.Request, code, description string) {
	slog.Info("rejected an authorization request", "error", code, "description", description)
	writeOAuthError(w, http.StatusBadRequest, code, description)
}

func redirectSuccess(w http.ResponseWriter, r *http.Request, redirectURI, code, state string) {
	target, err := url.Parse(redirectURI)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "unparseable redirect_uri")
		return
	}
	q := target.Query()
	q.Set("code", code)
	if state != "" {
		q.Set("state", state)
	}
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func redirectError(w http.ResponseWriter, r *http.Request, redirectURI, code, description, state string) {
	http.Redirect(w, r, errorRedirectURL(redirectURI, code, description, state), http.StatusFound)
}

func errorRedirectURL(redirectURI, code, description, state string) string {
	target, err := url.Parse(redirectURI)
	if err != nil {
		return redirectURI
	}
	q := target.Query()
	q.Set("error", code)
	q.Set("error_description", description)
	if state != "" {
		q.Set("state", state)
	}
	target.RawQuery = q.Encode()
	return target.String()
}
