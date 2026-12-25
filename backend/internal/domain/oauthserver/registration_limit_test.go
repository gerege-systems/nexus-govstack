/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
)

// Registration is open and writes a row per call, so it stands behind a budget
// of its own rather than the token endpoint's; a posted sign-out has a
// browser's. Needs no database: each budget
// here answers before the handler is reached.
func TestRegistrationStandsBehindItsOwnBudget(t *testing.T) {
	t.Setenv("SSO_ISSUER", "http://registration-limit.test")
	budget := func(name string) func(http.Handler) http.Handler {
		return func(http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Budget", name)
				w.WriteHeader(http.StatusTeapot)
			})
		}
	}
	router := chi.NewRouter()
	NewSSOProvider(nil).ProtocolRoutes(router, budget("token"), budget("introspect"), budget("register"), budget("form"))

	for path, want := range map[string]string{
		"/oauth2/register":   "register",
		"/oauth2/token":      "token",
		"/oauth2/revoke":     "token",
		"/oauth2/introspect": "introspect",
		"/oauth2/logout":     "form",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if got := rec.Header().Get("X-Budget"); got != want {
			t.Errorf("POST %s is behind the %q budget, want %q", path, got, want)
		}
	}
}

// The budget itself: one address may register RegistrationBurst clients in a
// row and is then refused, while another address is not.
func TestTheRegistrationBudgetRunsOutPerAddress(t *testing.T) {
	t.Setenv("TRUST_PROXY_HEADERS", "")
	limited := security.SharedRateLimitMiddleware(NewRegistrationLimiter(), nil)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) }))
	status := func(remoteAddr string) int {
		req := httptest.NewRequest(http.MethodPost, "/oauth2/register", nil)
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		limited.ServeHTTP(rec, req)
		return rec.Code
	}

	for i := 0; i < RegistrationBurst; i++ {
		if got := status("198.51.100.20:5000"); got != http.StatusCreated {
			t.Fatalf("registration %d of %d answered %d", i+1, RegistrationBurst, got)
		}
	}
	if got := status("198.51.100.20:5000"); got != http.StatusTooManyRequests {
		t.Errorf("a registration past the budget answered %d, want 429", got)
	}
	if got := status("198.51.100.21:5000"); got != http.StatusCreated {
		t.Errorf("another address answered %d, want 201", got)
	}
}
