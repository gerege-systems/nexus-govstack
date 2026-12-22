/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexustest_test

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexustest"
)

// failures is a testing.TB that keeps what RequireDeclaredRoutes reports
// instead of failing the test that is asking what it reports.
type failures struct {
	testing.TB
	reported []string
}

func (f *failures) Helper() {}
func (f *failures) Errorf(format string, args ...any) {
	f.reported = append(f.reported, fmt.Sprintf(format, args...))
}

func reportedFor(t *testing.T, m nexus.Module) []string {
	t.Helper()
	f := &failures{TB: t}
	nexustest.RequireDeclaredRoutes(f, m)
	sort.Strings(f.reported)
	return f.reported
}

// notes is a module that checks its own permissions (RoutePermissionPrefix is
// empty), so each route has to say who may call it. declared says whether its
// author has.
type notes struct {
	canary
	declared bool
}

// nobody is a permission store nothing here asks: the routes are read, not served.
type nobody struct{}

func (nobody) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	return nil, nil
}

func (notes) ID() string                    { return "io.example.nexustest_notes" }
func (notes) RoutePermissionPrefix() string { return "" }

func (n notes) RegisterRoutes(r chi.Router, gate func(http.Handler) http.Handler) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	say := func(mw func(http.Handler) http.Handler) chi.Router {
		if n.declared {
			return r.With(gate, mw)
		}
		return r.With(gate)
	}
	say(nexus.RequirePermission(nobody{}, "notes.manage")).Post("/api/v1/notes", ok)
	say(nexus.MembersOnly()).Get("/api/v1/notes/mine", ok)
	if n.declared {
		r.With(nexus.Public()).Get("/api/v1/notes/verify/{ref}", ok)
	} else {
		r.Get("/api/v1/notes/verify/{ref}", ok)
	}
}

// The kit fails an app's test for a route that does not say who may call it,
// and names what is missing — so the route is caught in the app's own CI, not
// in the platform's log after it shipped.
func TestTheKitNamesARouteThatDoesNotSayWhoMayCallIt(t *testing.T) {
	got := reportedFor(t, notes{})
	want := []string{
		"GET /api/v1/notes/mine is behind the gate and asks for no permission",
		"GET /api/v1/notes/verify/{ref} is not behind the gate",
		"POST /api/v1/notes is behind the gate and asks for no permission",
	}
	if len(got) != len(want) {
		t.Fatalf("reported %d routes, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("report %d is %q, want it to say %q", i, got[i], want[i])
		}
	}
}

// The same module once its author has said it, three ways: a permission, every
// member, and public.
func TestTheKitPassesAModuleWhoseRoutesSayWhoMayCallThem(t *testing.T) {
	if got := reportedFor(t, notes{declared: true}); len(got) != 0 {
		t.Errorf("every route is declared and the kit still reported:\n%s", strings.Join(got, "\n"))
	}
}

// A module written before any of this — the canary in nexustest_test.go, which
// has not changed — is read correctly: its RoutePermissionPrefix covers the
// route behind the gate, its person route is the person's own, and the one
// route it serves outside the gate is the one named.
func TestTheKitReadsAModuleWrittenBeforeRoutesDeclaredAnything(t *testing.T) {
	got := reportedFor(t, canary{})
	if len(got) != 1 || !strings.Contains(got[0], "GET /api/v1/kitcanary/count is not behind the gate") {
		t.Errorf("want only the ungated count route named, got:\n%s", strings.Join(got, "\n"))
	}
}
