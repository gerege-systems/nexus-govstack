/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// What the assembled router promises before any handler runs.
//
// route_policy_test.go asks whether a route is gated. This file asks about the
// things that sit above every route and belong to no plane: the hardening
// headers, and the CSRF gate.
// Each is a middleware somebody could drop from newRouter without a single
// route disappearing — and the route table would still be the one on record.
//
// Each has its own unit test beside it. The claim here is different: that it
// is mounted in the router this process actually serves.

// assembledRouter builds the real router, with the environment set before it is
// built. The headers middleware reads its
// environment once, at construction, so a t.Setenv after this returns changes
// nothing.
func assembledRouter(t *testing.T, env map[string]string) chi.Routes {
	t.Helper()
	dsn := testutil.DSN(t)
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv("APP_CATALOG_URL", "")

	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	server, err := newServer(pool, filepath.FromSlash("../../../catalog/apps.json"),
		cache.NewBus(context.Background(), nil))
	if err != nil {
		t.Fatalf("build the server: %v", err)
	}
	return server.router
}

func answer(t *testing.T, router chi.Routes, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	func() {
		// A handler reached without the state it needs panics; the recovery
		// middleware turns that into a 500, which is still an answer these
		// tests can read.
		defer func() { _ = recover() }()
		router.(http.Handler).ServeHTTP(rec, req)
	}()
	return rec
}

// Every answer carries the headers, including the ones nobody looks at until an
// audit asks. Asserted on /health because it is the one route that answers
// without a database, a session or a workspace — so a failure here is the
// middleware, not the handler.
func TestEveryAnswerCarriesTheHardeningHeaders(t *testing.T) {
	router := assembledRouter(t, map[string]string{"ENVIRONMENT": "development"})
	rec := answer(t, router, httptest.NewRequest(http.MethodGet, "/health", nil))

	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s is %q, want %q", header, got, want)
		}
	}
	// The legacy XSS filter switch is obsolete, and harmful in the browsers
	// that still honour it; the policy below is what confines scripts.
	if got := rec.Header().Get("X-XSS-Protection"); got != "" {
		t.Errorf("X-XSS-Protection is %q, want it absent", got)
	}
	// The policy's shape matters more than its exact text: no inline script,
	// nothing from another origin by default.
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "script-src 'self'") {
		t.Errorf("the content security policy does not confine scripts to this origin: %q", csp)
	}
	// 'wasm-unsafe-eval' compiles WebAssembly only; 'unsafe-eval' would let
	// JavaScript eval strings, and that stays out, as does inline script.
	for _, directive := range strings.Split(csp, ";") {
		sources := strings.Fields(directive)
		if len(sources) == 0 || sources[0] != "script-src" {
			continue
		}
		for _, source := range sources[1:] {
			if source == "'unsafe-eval'" || source == "'unsafe-inline'" {
				t.Errorf("the content security policy admits inline or evaluated script: %q", csp)
			}
		}
	}
	if rec.Header().Get("Permissions-Policy") == "" {
		t.Error("no Permissions-Policy: the camera, microphone and geolocation are left to the browser's default")
	}
	// HSTS is a production-only header: sending it from a development
	// deployment on http would pin somebody's browser to a scheme this
	// deployment does not serve.
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("a development deployment sent HSTS: %q", got)
	}
}

func TestAProductionDeploymentSendsHSTS(t *testing.T) {
	router := assembledRouter(t, map[string]string{"ENVIRONMENT": "production"})
	rec := answer(t, router, httptest.NewRequest(http.MethodGet, "/health", nil))
	if got := rec.Header().Get("Strict-Transport-Security"); !strings.Contains(got, "max-age=") {
		t.Errorf("production did not send HSTS: %q", got)
	}
}

// The gate that makes the cookie safe to hold. A write that carries a session
// cookie and no evidence of where it came from is refused before it reaches a
// handler; the same write from our own page is not.
func TestACookieCarryingWriteNeedsProofOfWhereItCameFrom(t *testing.T) {
	router := assembledRouter(t, map[string]string{"ENVIRONMENT": "development"})

	withCookie := func(header, value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: security.WorkspaceSessionCookie, Value: "a-session"})
		if header != "" {
			req.Header.Set(header, value)
		}
		return answer(t, router, req)
	}

	if rec := withCookie("", ""); rec.Code != http.StatusForbidden {
		t.Errorf("a cookie-carrying write with no Origin and no Sec-Fetch-Site answered %d, want 403", rec.Code)
	}
	if rec := withCookie("Sec-Fetch-Site", "cross-site"); rec.Code != http.StatusForbidden {
		t.Errorf("a cross-site write answered %d, want 403", rec.Code)
	}
	if rec := withCookie("Origin", "https://attacker.example"); rec.Code != http.StatusForbidden {
		t.Errorf("a write from an origin nobody allowed answered %d, want 403", rec.Code)
	}
	// Our own page says so, and the request goes through to the handler —
	// whatever the handler then makes of a session that does not exist.
	if rec := withCookie("Sec-Fetch-Site", "same-origin"); rec.Code == http.StatusForbidden {
		t.Errorf("a write from our own page was refused as cross-site: %s", rec.Body.String())
	}

	// A request with no cookie never enters the gate: a client holding a bearer
	// token, or a sign-in, must not need a browser's headers. The username
	// sign-in is off by default (auth.SignInMethods) and would answer its own
	// 403, which is not the gate this test is about — so it is switched on.
	t.Setenv("AUTH_USERNAME_LOGIN", "true")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"","password":""}`))
	req.Header.Set("Content-Type", "application/json")
	if rec := answer(t, router, req); rec.Code == http.StatusForbidden {
		t.Errorf("a request with no cookie was refused by the CSRF gate: %s", rec.Body.String())
	}
}

// Health is what an orchestrator reads: "ok", to anybody. Which build this is
// is told only to somebody signed in — a stranger learns that the deployment
// answers and nothing about what it runs.
func TestHealthNamesTheBuildOnlyToSomebodySignedIn(t *testing.T) {
	router := assembledRouter(t, map[string]string{"ENVIRONMENT": "development"})
	config.ProductVersion = "2.0.0"
	t.Cleanup(func() { config.ProductVersion = "" })

	health := func(bearer string) map[string]string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := answer(t, router, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("/health answered %d", rec.Code)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("the health answer is not JSON: %v", err)
		}
		if body["status"] != "ok" {
			t.Errorf("the health answer does not say ok: %+v", body)
		}
		return body
	}
	namesTheBuild := func(body map[string]string) bool {
		_, platform := body["platform_version"]
		_, product := body["version"]
		return platform || product
	}

	if body := health(""); namesTheBuild(body) {
		t.Errorf("the health answer names the build to a caller with no session: %+v", body)
	}
	if body := health("not-a-session"); namesTheBuild(body) {
		t.Errorf("the health answer names the build to a caller with a token that is no session: %+v", body)
	}

	ctx := context.Background()
	pool := testutil.DB(t)
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var workspaceID, userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.workspaces (name, slug) VALUES ($1,$1) RETURNING id::text`,
		"healthtest-"+suffix).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.workspaces WHERE id=$1`, workspaceID)
	})
	if err := pool.QueryRow(ctx,
		`INSERT INTO registry.users (email, password_hash, name) VALUES ($1,'x','t') RETURNING id::text`,
		"healthtest-"+suffix+"@example.mn").Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.users WHERE id=$1`, userID)
	})
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1,$2)`, workspaceID, userID); err != nil {
		t.Fatal(err)
	}
	token, err := auth.NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO workspace.sessions (token_hash, user_id, workspace_id, auth_method, user_agent, ip_address, expires_at)
		 VALUES ($1, $2::uuid, $3::uuid, 'password', 'test', '127.0.0.1', NOW() + interval '30 minutes')`,
		auth.HashSessionToken(token), userID, workspaceID); err != nil {
		t.Fatal(err)
	}

	body := health(token)
	if body["platform_version"] != config.PlatformVersion {
		t.Errorf("the health answer does not name the build to somebody signed in: %+v", body)
	}
	// The product's own version is a distribution's to declare.
	if body["version"] != "2.0.0" {
		t.Errorf("the health answer does not name the declared product version: %+v", body)
	}
}

// A preflight for PATCH, or for a request carrying an API key, is answered:
// a method or header the preflight does not name is a request the browser
// never sends.
func TestThePreflightAdmitsPatchAndAnAPIKey(t *testing.T) {
	router := assembledRouter(t, map[string]string{"ENVIRONMENT": "development", "ALLOWED_ORIGINS": "http://localhost:3000"})
	req := httptest.NewRequest(http.MethodOptions, "/api/v1/me", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Access-Control-Request-Method", http.MethodPatch)
	req.Header.Set("Access-Control-Request-Headers", "x-api-key")
	rec := answer(t, router, req)
	if got := rec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, http.MethodPatch) {
		t.Errorf("the preflight does not allow PATCH: %q", got)
	}
	if got := strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers")); !strings.Contains(got, "x-api-key") {
		t.Errorf("the preflight does not allow X-API-Key: %q", got)
	}
}
