/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Which of a module's routes do not say who may call them.
//
// A module is handed the root router and a gate, and whether a route ends up
// behind the gate, and behind a permission, is the module's own line of code.
// The platform cannot refuse what a module mounted without breaking apps that
// are already installed somewhere, so it reads what each route declares
// (nexus.RouteAccessOf) and names the ones that declare nothing, at start-up,
// once per module. nexustest.RequireDeclaredRoutes fails on the same routes in
// the app's own tests.

// moduleRoute is one route and the middleware in front of it, the process-wide
// middleware left out.
type moduleRoute struct {
	method, pattern string
	middlewares     []func(http.Handler) http.Handler
}

// newRoutes returns the routes mounted on r since the last call with the same
// known, and adds them to it. The first call takes stock of what the platform
// mounted itself; each later one returns what one module added.
func newRoutes(r chi.Routes, known map[string]bool) []moduleRoute {
	global := len(r.Middlewares())
	var added []moduleRoute
	// The walk function below never fails, so neither does the walk.
	_ = chi.Walk(r, func(method, pattern string, _ http.Handler, middlewares ...func(http.Handler) http.Handler) error {
		key := method + " " + pattern
		if known[key] {
			return nil
		}
		known[key] = true
		if len(middlewares) >= global {
			middlewares = middlewares[global:]
		}
		// Copied: chi appends each route's own middleware to one shared slice,
		// so the one it hands over is only good until the next route.
		added = append(added, moduleRoute{method, pattern, append([]func(http.Handler) http.Handler(nil), middlewares...)})
		return nil
	})
	return added
}

// undeclaredRoutes is one line for each of a module's routes that leaves who
// may call it unsaid: the route, and what is missing.
//
// A module's pages (/r/…) are left out: the platform closes that mount itself
// (mountPages), and a page is a screen every member with the app may open.
func undeclaredRoutes(module nexus.Module, routes []moduleRoute) []string {
	prefix := nexus.RoutePermissionPrefixOf(module)
	var undeclared []string
	for _, route := range routes {
		if strings.HasPrefix(route.pattern, "/r/") {
			continue
		}
		if gap := nexus.RouteAccessOf(route.middlewares...).Gap(prefix); gap != "" {
			undeclared = append(undeclared, route.method+" "+route.pattern+" "+gap)
		}
	}
	sort.Strings(undeclared)
	return undeclared
}

// warnUndeclaredRoutes names them in the log. The routes are served as they
// were: this is the notice an app's author acts on, not a refusal.
func warnUndeclaredRoutes(module nexus.Module, routes []moduleRoute) {
	undeclared := undeclaredRoutes(module, routes)
	if len(undeclared) == 0 {
		return
	}
	slog.Warn("a module's routes do not say who may call them; they are served as before. "+
		"Deprecated: declare a permission, nexus.MembersOnly() or nexus.Public() on each (docs/MODULES.md)",
		"app_id", module.ID(), "count", len(undeclared), "routes", undeclared)
}
