/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Which ways in the sign-in card offers, and the API accepts.
 *
 * Two, each a setting (kernel/settings EIDLogin, UsernameLogin): e-ID,
 * and a username or e-mail with its password, both on by default.
 * The card reads them from /auth/sso/config; the routes that start a sign-in
 * are wrapped in RequireSignInMethod, so a method switched off in /admin
 * is refused by the server too rather than merely not drawn.
 */

package auth

import (
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// The sign-in methods RequireSignInMethod gates.
const (
	MethodEID      = "eid"
	MethodUsername = "username"
	MethodPasskey  = "passkey"
)

// SignInMethods reports which methods are on. With both switched off e-ID
// stays on: an operator who turned the last one off did not mean to lock
// every person out, and an administrator cannot refuse a pair of values the way
// it refuses one.
func SignInMethods() (eid, username bool) {
	eid, username = settings.Bool(settings.EIDLogin), settings.Bool(settings.UsernameLogin)
	if !eid && !username {
		eid = true
	}
	return eid, username
}

// SignInMethodEnabled reports whether one method is on.
func SignInMethodEnabled(method string) bool {
	eid, username := SignInMethods()
	switch method {
	case MethodEID:
		return eid
	case MethodUsername:
		return username
	case MethodPasskey:
		// A passkey rides on the username sign-in: with that off, it is off too.
		return username && settings.Bool(settings.WebAuthnLogin)
	}
	return false
}

// RequireSignInMethod refuses a sign-in route whose method is switched off.
// 403 with a code rather than 404: the route exists, this deployment has
// closed it, and a client that reads the code can say so.
func RequireSignInMethod(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if SignInMethodEnabled(method) {
			next(w, r)
			return
		}
		httpx.JSON(w, http.StatusForbidden, map[string]any{
			"error": "this way of signing in is switched off on this deployment",
			"code":  "sign_in_method_disabled",
		})
	}
}
