/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package admin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/admin"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// The setup page makes exactly one first administrator: the caller who shows
// the code from a fresh session stronger than a password, and nobody after.
func TestTheSetupPageMakesOneFirstAdministrator(t *testing.T) {
	owner, app := testutil.DB(t), testutil.AppPool(t)
	alone(t, owner)
	t.Setenv("SSO_DEFAULT_CLIENT_SECRET", "a-test-secret")
	code := auth.SetupCode()
	if len(code) != 24 || code != auth.SetupCode() {
		t.Fatalf("the setup code %q should be 24 characters and the same each time", code)
	}

	idOf := func(email string) string {
		var id string
		if err := owner.QueryRow(context.Background(), `SELECT id::text FROM registry.users WHERE email = $1`, email).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := idOf(user(t, owner)), idOf(user(t, owner))

	router := chi.NewRouter()
	session := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := nexus.WithUser(r.Context(), nexus.UserClaims{UserID: r.Header.Get("X-Test-User")})
			ctx = context.WithValue(ctx, standingKey{}, r.Header.Get("X-Test-Standing"))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
	admin.NewHandlers(app, settings.NewStore(app), credentials.NewStore(app), func(string) {}, testCatalog, standings{}).Routes(router, session)
	do := func(method, path, userID, standing, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-Test-User", userID)
		req.Header.Set("X-Test-Standing", standing)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	claim := func(userID, standing, code string) *httptest.ResponseRecorder {
		return do(http.MethodPost, "/api/v1/setup/claim", userID, standing, `{"code":"`+code+`"}`)
	}

	if rec := do(http.MethodGet, "/api/v1/setup", "", "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"open":true`) {
		t.Fatalf("a deployment nobody administers should be open: %d %s", rec.Code, rec.Body.String())
	}
	// The setup page's e-ID sign-in may open the first account in private mode.
	if !auth.SetupAdmits(context.Background(), app, code) || auth.SetupAdmits(context.Background(), app, "not-the-code") {
		t.Fatal("SetupAdmits should take the setup code, and only it, while nobody administers the deployment")
	}
	refused(t, claim(first, "", "not-the-code"), http.StatusForbidden, admin.CodeSetupBadCode, "a wrong code")
	refused(t, claim(first, "password", code), http.StatusForbidden, admin.CodeSetupSignInID, "a password-only session")
	refused(t, claim(first, "old", code), http.StatusForbidden, admin.CodeSetupSignInID, "a session from hours ago")

	// Copied out of a log: case and space do not matter.
	if rec := claim(first, "", "  "+strings.ToUpper(code)+" "); rec.Code != http.StatusNoContent {
		t.Fatalf("the claim answered %d: %s", rec.Code, rec.Body.String())
	}
	var isAdmin bool
	if err := owner.QueryRow(context.Background(), `SELECT is_admin FROM registry.users WHERE id::text = $1`, first).Scan(&isAdmin); err != nil {
		t.Fatal(err)
	}
	if !isAdmin {
		t.Fatal("the claimant is not an administrator")
	}
	var audited int
	if err := owner.QueryRow(context.Background(),
		`SELECT count(*) FROM workspace.audit_events WHERE workspace_id IS NULL AND user_id = $1 AND action = 'admin.claimed'`,
		first).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 1 {
		t.Fatalf("audit rows for the claim = %d, want 1", audited)
	}

	refused(t, claim(second, "", code), http.StatusConflict, admin.CodeSetupClosed, "a second claim")
	if rec := do(http.MethodGet, "/api/v1/setup", "", "", ""); !strings.Contains(rec.Body.String(), `"open":false`) {
		t.Fatalf("a set-up deployment should be closed: %s", rec.Body.String())
	}
	if auth.SetupAdmits(context.Background(), app, code) {
		t.Fatal("SetupAdmits still opens accounts after the deployment has an administrator")
	}
	if err := admin.Claim(context.Background(), app, second); err == nil {
		t.Fatal("Claim made a second administrator")
	}
}
