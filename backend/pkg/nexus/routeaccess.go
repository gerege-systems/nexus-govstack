/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"net/http"
)

// Who may call a route, said where the route is registered.
//
// RegisterRoutes hands a module the root router, so a route outside the gate
// and a route inside it are the same line with one word missing, and a route
// inside the gate with no permission is open to every member of every
// workspace that has the app. Neither mistake fails a build or a test.
//
// So a route says who may call it, in its own middleware:
//
//	r.Route("/api/v1/notes", func(nr chi.Router) {
//	    nr.Use(gate)
//	    nr.With(nexus.RequirePermission(perms, "notes.read")).Get("/", m.list)
//	    nr.With(nexus.MembersOnly()).Get("/mine", m.mine) // every member; the handler decides the rest
//	})
//	r.With(nexus.Public()).Get("/api/v1/notes/verify/{ref}", m.verify) // no session, on purpose
//
// A module whose RoutePermissionPrefix is not empty has said it for every
// route behind the gate, and a UserApp route behind the person gate is the
// person's own. A route that says nothing is still served as it always was;
// the platform names it in the log at start-up and
// nexustest.RequireDeclaredRoutes fails on it.
//
// The declaration is read from the handler a middleware returns, never by
// serving a request: RouteAccessOf wraps a placeholder in each middleware, as
// chi does when it builds the chain, and looks at what came back.

// The platform gates a route can sit behind (RouteAccess.Gate).
const (
	// GateWorkspace is the gate RegisterRoutes is handed: a signed-in member
	// of a workspace that has the app installed.
	GateWorkspace = "workspace"
	// GateUser is the gate RegisterUserRoutes is handed: a signed-in
	// person who has the app for themselves.
	GateUser = "user"
)

// RouteAccess is what the middleware in front of one route says about who may
// call it.
type RouteAccess struct {
	// Gate is the platform gate in front of the route — GateWorkspace or
	// GateUser — and empty when there is none.
	Gate string
	// Permissions are the codes RequirePermission asks for on the way in.
	Permissions []string
	// MembersOnly and Public are the two things a route may say instead of
	// naming a permission.
	MembersOnly bool
	Public      bool
}

// accessHandler is the handler every declaring middleware returns: the
// handler it would have returned anyway, and what it declares.
type accessHandler struct {
	http.Handler
	access RouteAccess
}

// GateHandler marks h as a platform gate of the given kind. It is for whoever
// mounts modules — the platform, or a test kit standing in for it — and is
// what lets RouteAccessOf tell a route behind the gate from one beside it. It
// changes nothing about how h answers.
func GateHandler(gate string, h http.Handler) http.Handler {
	return &accessHandler{Handler: h, access: RouteAccess{Gate: gate}}
}

// Public declares a route that answers without a session, on purpose: a
// verification link, a webhook that carries its own secret, a public register.
// It goes on a route that is not behind the gate, and checks nothing.
func Public() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return &accessHandler{Handler: next, access: RouteAccess{Public: true}}
	}
}

// MembersOnly declares a route every member of a workspace that has the
// app may call: the handler decides anything finer, or there is nothing finer
// to decide. It goes after the gate, and refuses a request the gate has not
// admitted — one with no caller or no workspace — so a route that says
// MembersOnly and was left outside the gate answers 401 rather than serving.
func MembersOnly() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return &accessHandler{
			access: RouteAccess{MembersOnly: true},
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := UserFromContext(r.Context()); err != nil {
					Error(w, http.StatusUnauthorized, "unauthorized")
					return
				}
				if _, ok := RequireWorkspace(w, r); !ok {
					return
				}
				next.ServeHTTP(w, r)
			}),
		}
	}
}

// RouteAccessOf reads what a route's middleware declares. middlewares are the
// ones in front of the route, as chi.Walk hands them over.
//
// A middleware this package did not make declares nothing, whatever it checks
// when a request arrives: what it does is not something anybody can read.
func RouteAccessOf(middlewares ...func(http.Handler) http.Handler) RouteAccess {
	var access RouteAccess
	for _, mw := range middlewares {
		declared, ok := wrap(mw).(*accessHandler)
		if !ok {
			continue
		}
		if declared.access.Gate != "" {
			access.Gate = declared.access.Gate
		}
		access.Permissions = append(access.Permissions, declared.access.Permissions...)
		access.MembersOnly = access.MembersOnly || declared.access.MembersOnly
		access.Public = access.Public || declared.access.Public
	}
	return access
}

// wrap asks a middleware for its handler, the call chi makes when a route is
// registered. A middleware that cannot be asked declares nothing.
func wrap(mw func(http.Handler) http.Handler) (h http.Handler) {
	if mw == nil {
		return nil
	}
	defer func() {
		if recover() != nil {
			h = nil
		}
	}()
	return mw(http.NotFoundHandler())
}

// Gap says what a route leaves unsaid, or "" when it says who may call it.
// routePermissionPrefix is the module's (RoutePermissionPrefixOf): not empty
// means the workspace gate already asks for `prefix.read` or `prefix.manage`
// on every route behind it.
func (a RouteAccess) Gap(routePermissionPrefix string) string {
	switch {
	case a.Public && a.Gate != "":
		return "declares nexus.Public and sits behind the " + a.Gate + " gate; it is one or the other"
	case a.Public, a.Gate == GateUser:
		return ""
	case a.Gate == "":
		return "is not behind the gate the module was handed, so it answers without a session; " +
			"put it behind the gate, or declare nexus.Public()"
	case routePermissionPrefix != "", len(a.Permissions) > 0, a.MembersOnly:
		return ""
	default:
		return "is behind the gate and asks for no permission, so every member of a workspace that " +
			"has the app may call it; add nexus.RequirePermission, or declare nexus.MembersOnly()"
	}
}
