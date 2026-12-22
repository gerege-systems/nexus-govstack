/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// gateOf is a platform gate as a host makes one: whatever it does to a
// request, marked with nexus.GateHandler.
func gateOf(kind string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler { return nexus.GateHandler(kind, next) }
}

// opaque is a middleware this package did not make: it may well check
// something, and nothing can read what.
func opaque(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, r) })
}

var served = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })

// Every way a module registers a route today, and the three ways it can now
// say who may call one, read back from a real chi router: Use on a subrouter,
// With on a route, a Group, a Mount.
func TestARouteSaysWhoMayCallItOrIsNamed(t *testing.T) {
	gate, userGate := gateOf(nexus.GateWorkspace), gateOf(nexus.GateUser)
	perms := grants{}

	r := chi.NewRouter()
	r.Get("/open", served)
	r.With(opaque).Get("/open-behind-its-own-check", served)
	r.With(nexus.Public()).Get("/public", served)
	r.With(gate, nexus.Public()).Get("/public-behind-the-gate", served)
	r.With(nexus.MembersOnly()).Get("/members-outside-the-gate", served)
	r.With(userGate).Get("/person", served)
	r.Route("/gated", func(gr chi.Router) {
		gr.Use(gate)
		gr.Get("/bare", served)
		gr.With(opaque).Get("/own-check", served)
		gr.With(nexus.MembersOnly()).Get("/members", served)
		gr.With(nexus.RequirePermission(perms, "notes.read")).Get("/permission", served)
		gr.Group(func(admin chi.Router) {
			admin.Use(nexus.RequirePermission(perms, "notes.manage"))
			admin.Post("/grouped", served)
		})
	})
	mounted := chi.NewRouter()
	mounted.Get("/leaf", served)
	r.With(gate, nexus.MembersOnly()).Mount("/mounted", mounted)

	// The gap each route leaves when the module declares no permission prefix,
	// by the first words of the reason; "" is a route that says who may call it.
	want := map[string]string{
		"GET /open":                      "is not behind the gate",
		"GET /open-behind-its-own-check": "is not behind the gate",
		"GET /public":                    "",
		"GET /public-behind-the-gate":    "declares nexus.Public and sits behind the workspace gate",
		"GET /members-outside-the-gate":  "is not behind the gate",
		"GET /person":                    "",
		"GET /gated/bare":                "is behind the gate and asks for no permission",
		"GET /gated/own-check":           "is behind the gate and asks for no permission",
		"GET /gated/members":             "",
		"GET /gated/permission":          "",
		"POST /gated/grouped":            "",
		"GET /mounted/leaf":              "",
	}
	got := map[string]nexus.RouteAccess{}
	err := chi.Walk(r, func(method, pattern string, _ http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		got[method+" "+pattern] = nexus.RouteAccessOf(middlewares...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("the router serves %d routes, the test expects %d: %v", len(got), len(want), got)
	}
	for route, reason := range want {
		access, ok := got[route]
		if !ok {
			t.Errorf("%s is not served", route)
			continue
		}
		gap := access.Gap("")
		if reason == "" && gap != "" {
			t.Errorf("%s says who may call it and was named anyway: %s", route, gap)
		}
		if reason != "" && !strings.HasPrefix(gap, reason) {
			t.Errorf("%s: the gap is %q, want it to start %q", route, gap, reason)
		}
	}

	// What was read, not only whether something was.
	if a := got["POST /gated/grouped"]; a.Gate != nexus.GateWorkspace || !slices.Equal(a.Permissions, []string{"notes.manage"}) {
		t.Errorf("the grouped route reads as %+v", a)
	}
	if a := got["GET /person"]; a.Gate != nexus.GateUser {
		t.Errorf("the person route reads as %+v", a)
	}

	// A module with a RoutePermissionPrefix has said it for every route behind
	// the gate, and for none outside it.
	if gap := got["GET /gated/bare"].Gap("notes"); gap != "" {
		t.Errorf("a route behind the gate of a module with a permission prefix was named: %s", gap)
	}
	if gap := got["GET /open"].Gap("notes"); gap == "" {
		t.Error("a permission prefix closed a route that is not behind the gate")
	}
}

// Reading a declaration never serves a request and survives a middleware that
// cannot be asked.
func TestReadingADeclarationServesNothing(t *testing.T) {
	reached := false
	handlerRuns := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })
	}
	panics := func(http.Handler) http.Handler { panic("built with a dependency that is not there") }

	access := nexus.RouteAccessOf(handlerRuns, panics, nil, nexus.MembersOnly())
	if reached {
		t.Error("a middleware's handler ran while its declaration was being read")
	}
	if !access.MembersOnly {
		t.Errorf("the declaration after a middleware that panics was lost: %+v", access)
	}
}

// The markers change nothing about a request the gate admitted, and MembersOnly
// refuses one it did not.
func TestTheMarkersServeWhatTheyDeclare(t *testing.T) {
	status := func(mw func(http.Handler) http.Handler, claims *nexus.UserClaims) int {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if claims != nil {
			ctx := nexus.WithUser(req.Context(), *claims)
			if claims.WorkspaceID != "" {
				ctx = nexus.WithWorkspaceID(ctx, claims.WorkspaceID)
			}
			req = req.WithContext(ctx)
		}
		rec := httptest.NewRecorder()
		mw(served).ServeHTTP(rec, req)
		return rec.Code
	}
	member := &nexus.UserClaims{UserID: "user-1", WorkspaceID: "workspace-1"}
	citizen := &nexus.UserClaims{UserID: "user-1"}

	if got := status(nexus.Public(), nil); got != http.StatusNoContent {
		t.Errorf("a Public route answered a stranger %d", got)
	}
	if got := status(nexus.MembersOnly(), member); got != http.StatusNoContent {
		t.Errorf("a MembersOnly route answered a member %d", got)
	}
	if got := status(nexus.MembersOnly(), nil); got != http.StatusUnauthorized {
		t.Errorf("a MembersOnly route outside the gate answered a stranger %d", got)
	}
	if got := status(nexus.MembersOnly(), citizen); got != http.StatusUnauthorized {
		t.Errorf("a MembersOnly route answered a person acting in no workspace %d", got)
	}
	if got := status(gateOf(nexus.GateWorkspace), nil); got != http.StatusNoContent {
		t.Errorf("GateHandler changed what the handler it marks answers: %d", got)
	}
}

// A declared permission is checked before the handler, by the middleware that
// declares it: the handler below would serve anybody.
func TestADeclaredPermissionIsEnforcedBeforeTheHandler(t *testing.T) {
	call := func(held grants) (status int, reached bool) {
		r := chi.NewRouter()
		r.With(gateOf(nexus.GateWorkspace), nexus.RequirePermission(held, "notes.manage")).
			Post("/api/v1/notes", func(w http.ResponseWriter, _ *http.Request) {
				reached = true
				w.WriteHeader(http.StatusCreated)
			})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/notes", nil)
		req = req.WithContext(nexus.WithUser(req.Context(), nexus.UserClaims{UserID: "user-1", WorkspaceID: "workspace-1"}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code, reached
	}

	if status, reached := call(grants{"notes.read": true}); status != http.StatusForbidden || reached {
		t.Errorf("a member without the permission got %d (handler reached: %v), want 403 and no handler", status, reached)
	}
	if status, reached := call(grants{"notes.manage": true}); status != http.StatusCreated || !reached {
		t.Errorf("a member holding the permission got %d (handler reached: %v), want 201", status, reached)
	}
}
