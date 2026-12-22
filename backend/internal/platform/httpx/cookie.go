/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package httpx

import (
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
)

// SetCookie sets a short-lived flow cookie: HttpOnly, SameSite=Lax, Secure in
// production (config.IsProduction), living maxAge seconds.
//
// Lax because the flows that use it either finish with a same-origin fetch or
// arrive on a top-level navigation from another origin (an OIDC callback),
// which a Strict cookie is not sent on.
func SetCookie(w http.ResponseWriter, name, value, path string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   config.IsProduction(),
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearCookie expires a cookie SetCookie set. The attributes match, or the
// browser treats it as a different cookie and keeps the original.
func ClearCookie(w http.ResponseWriter, name, path string) {
	SetCookie(w, name, "", path, -1)
}
