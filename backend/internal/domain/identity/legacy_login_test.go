/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
)

// The legacy OAuth sign-in (/auth/eid/login) took a code with no state and no
// PKCE and called the result verified. Nothing calls it — the QR, push and
// binding flows replaced it — so it is not mounted at all.
func TestTheLegacyEIDLoginIsNotMounted(t *testing.T) {
	r := chi.NewRouter()
	pass := func(next http.Handler) http.Handler { return next }
	(&Handlers{}).SignInRoutes(r, pass, pass, pass, pass, pass)
	_ = chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if route == "/auth/eid/login" {
			t.Errorf("%s %s is still mounted", method, route)
		}
		return nil
	})
}
