/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
)

// /health without a database: the answer is "ok" either way, and the build is
// in it only when the caller is signed in. hardening_test.go asks the same of
// the assembled router with a real session.
func TestTheHealthAnswerNamesTheBuildOnlyWhenSignedIn(t *testing.T) {
	config.ProductVersion = "2.0.0"
	t.Cleanup(func() { config.ProductVersion = "" })

	health := func(signedIn bool) map[string]string {
		t.Helper()
		rec := httptest.NewRecorder()
		healthHandler(func(*http.Request) bool { return signedIn }).
			ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/health answered %d", rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control is %q; an answer that depends on the caller must not be kept", got)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("the health answer is not JSON: %v", err)
		}
		return body
	}

	stranger := health(false)
	if len(stranger) != 1 || stranger["status"] != "ok" {
		t.Errorf("a caller with no session is told more than the status: %+v", stranger)
	}
	known := health(true)
	if known["status"] != "ok" || known["platform_version"] != config.PlatformVersion || known["version"] != "2.0.0" {
		t.Errorf("a signed-in caller is not told the build: %+v", known)
	}

	// The product's own version is a distribution's to declare; without it the
	// answer does not pass the core's off as the product's.
	config.ProductVersion = ""
	if v, named := health(true)["version"]; named {
		t.Errorf("the health answer names a product version nobody declared: %q", v)
	}
}

// A session is looked for only when the request carries a credential and the
// process may reach the database; then any one gate passing is enough.
func TestCarriesLiveSession(t *testing.T) {
	asked := 0
	pass := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked++
			next.ServeHTTP(w, r)
		})
	}
	refuse := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			asked++
			w.Header().Set("Set-Cookie", "session_token=; Max-Age=0")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		})
	}
	request := func(header, value string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		if header != "" {
			req.Header.Set(header, value)
		}
		return req
	}
	probed, pending := &readiness{guard: fakeGuard(true)}, &readiness{guard: fakeGuard(false)}

	for _, tc := range []struct {
		name   string
		ready  *readiness
		gates  []func(http.Handler) http.Handler
		req    *http.Request
		want   bool
		asked  int
		reason string
	}{
		{"no credential", probed, []func(http.Handler) http.Handler{pass}, request("", ""), false, 0,
			"a probe must be answered without asking a gate"},
		{"a cookie, isolation pending", pending, []func(http.Handler) http.Handler{pass}, request("Cookie", "session_token=x"), false, 0,
			"nothing reaches the database before isolation is probed"},
		{"a cookie, every gate refuses", probed, []func(http.Handler) http.Handler{refuse, refuse}, request("Cookie", "session_token=x"), false, 2,
			"each gate is asked before the answer is no"},
		{"a bearer, the second gate passes", probed, []func(http.Handler) http.Handler{refuse, pass}, request("Authorization", "Bearer x"), true, 2,
			"one live session is enough"},
		{"a cookie, the first gate passes", probed, []func(http.Handler) http.Handler{pass, refuse}, request("Cookie", "session_token=y"), true, 1,
			"the rest are not asked once one has passed"},
		{"no readiness at all", nil, []func(http.Handler) http.Handler{pass}, request("Cookie", "session_token=x"), true, 1,
			"a server built without a guard has nothing pending"},
	} {
		asked = 0
		if got := carriesLiveSession(tc.ready, tc.gates...)(tc.req); got != tc.want || asked != tc.asked {
			t.Errorf("%s: signed in %v after asking %d gates, want %v after %d (%s)",
				tc.name, got, asked, tc.want, tc.asked, tc.reason)
		}
	}
}
