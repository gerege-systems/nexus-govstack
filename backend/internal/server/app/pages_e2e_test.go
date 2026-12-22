/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A module's own pages (nexus.PageServer), end to end: mounted at /r/<slug>/
 * behind the app gate, frameable by this origin only, and a cookie write from
 * the frame to the module's API passing CSRF exactly when it is same-origin.
 *
 *	TEST_DATABASE_URL=postgres://... go test ./internal/server/app/
 */

package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// pagesProbeModule forgets to wrap its page in the gate on purpose: the mount
// must close it anyway.
type pagesProbeModule struct{ gateProbeModule }

func (m pagesProbeModule) RegisterRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	r.Route("/api/v1/"+m.prefix, func(pr chi.Router) {
		pr.Use(gate)
		pr.Post("/save", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	})
}

func (pagesProbeModule) RegisterPages(r chi.Router, _ func(http.Handler) http.Handler) {
	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><title>units</title><p>" + nexus.WorkspaceOf(r.Context())))
	})
}

func TestAModulesPagesAreGatedFrameableHereAndWriteThroughCSRF(t *testing.T) {
	t.Setenv("ALLOWED_ORIGINS", "https://nexus.example")
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	slug := "pages-" + suffix
	appID := "io.gerege.test." + slug
	nexus.Register(pagesProbeModule{gateProbeModule{id: appID, prefix: slug}})

	f := newGateFixture(t)
	if _, err := f.pool.Exec(t.Context(),
		`INSERT INTO registry.apps (id, slug, name) VALUES ($1, $2, 'Pages probe')`, appID, slug); err != nil {
		t.Fatalf("app: %v", err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(t.Context(), `DELETE FROM registry.apps WHERE id = $1`, appID) })
	// The process-wide pair pkg/host puts in front of every plane.
	handler := security.HeadersMiddleware(security.CSRFMiddleware(f.router))
	send := func(method, target string, cookie bool, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		if cookie {
			req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.token})
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	page := "/r/" + slug + "/"

	if res := send(http.MethodGet, page, false, nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("a page answered %d with no session, want 401", res.Code)
	}
	if res := send(http.MethodGet, page, true, nil); res.Code != http.StatusForbidden {
		t.Fatalf("a page answered %d before the app was installed, want 403", res.Code)
	}
	f.install(t, appID)
	res := send(http.MethodGet, page, true, nil)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), f.workspaceID) {
		t.Fatalf("the installed page answered %d %q, want 200 naming the workspace", res.Code, res.Body.String())
	}
	if got := res.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Errorf("the page's X-Frame-Options is %q, want SAMEORIGIN", got)
	}
	if got := res.Header().Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'self'") {
		t.Errorf("the page's CSP %q does not limit framing to this origin", got)
	}

	save := "/api/v1/" + slug + "/save"
	sameOrigin := map[string]string{"Origin": "https://nexus.example", "Sec-Fetch-Site": "same-origin"}
	res = send(http.MethodPost, save, true, sameOrigin)
	if res.Code != http.StatusNoContent {
		t.Fatalf("a same-origin cookie write from the frame answered %d, want 204: %s", res.Code, res.Body.String())
	}
	if got := res.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("the API's X-Frame-Options is %q, want DENY", got)
	}
	crossOrigin := map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}
	if res := send(http.MethodPost, save, true, crossOrigin); res.Code != http.StatusForbidden {
		t.Fatalf("a cross-origin cookie write answered %d, want 403", res.Code)
	}
}
