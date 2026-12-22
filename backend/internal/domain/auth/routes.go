/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import "github.com/go-chi/chi/v5"

// PublicRoutes are the sign-in package's routes that answer without a session.
//
// Here rather than in internal/server/app because its service.go was the
// one every feature edited to add a line, and therefore the one every pair of
// pull requests collided in. The composition root decides where this is
// mounted and what stands in front of it; which paths the package serves is
// the package's to say.
func (h *Handlers) PublicRoutes(r chi.Router) {
	r.Post("/auth/logout", h.HandleLogout)
}

// Routes are the sign-in package's routes inside the authenticated group.
func (h *Handlers) Routes(r chi.Router) {
	// The signed-in user and the workspace they stand in: what the shell
	// reads first on every screen. GET /profile used to answer the same
	// question for the profile screen and has been folded into this path.
	r.Get("/me", h.HandleMe)
	// Ending the session in front of you needs no proof beyond the
	// cookie; ending the ones you cannot see is a decision about an
	// account, so it sits behind authentication with the rest.
	r.Post("/auth/logout-all", h.HandleLogoutEverywhere)
	// The same, one at a time (self_sessions.go): the caller's open sessions
	// and signed-in devices, and ending one of them by id. Reading is the
	// person's own record; ending one is the decision above, so not for an
	// operator acting as them.
	r.Get("/me/sessions", h.HandleOwnSessions)
	r.Post("/me/sessions/{id}/revoke", h.HandleRevokeOwnSession)
	// Which workspaces this person may act for, and moving the session to
	// one of them. Both cross workspaces by definition, so they run on the
	// platform path — see HandleWorkspaces.
	r.Get("/me/workspaces", h.HandleWorkspaces)
	r.Post("/auth/workspace", h.HandleSwitchWorkspace)
}
