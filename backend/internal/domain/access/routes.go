/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package access

import (
	"github.com/go-chi/chi/v5"
)

// Routes are the active workspace's access control, inside the authenticated
// group: its members, their roles, invitations and the roles themselves, each
// a collection at the root scoped by the session's workspace. Anybody in the
// workspace reads its members; every change is admin-only, since authorization
// configuration could otherwise be used to self-elevate. Paths are registered
// whole rather than under a /workspace sub-router: other packages own routes
// below /workspace too, and chi panics when one prefix is mounted twice.
func (h *Handlers) Routes(r chi.Router) {
	r.Get("/workspace/members", h.HandleMembers)
	r.Group(func(ar chi.Router) {
		ar.Use(h.authn.RequireAdmin)
		ar.Get("/workspace/access", h.HandleAccessOverview)
		ar.Post("/roles", h.HandleCreateRole)
		ar.Put("/roles/{id}", h.HandleUpdateRole)
		ar.Delete("/roles/{id}", h.HandleDeleteRole)
		ar.Put("/roles/{id}/permissions", h.HandleSetRolePermissions)
		ar.Put("/members/{id}/roles", h.HandleSetMemberRoles)
		ar.Put("/members/{id}/role", h.HandleSetRole)
		ar.Delete("/members/{id}", h.HandleRemoveMember)
		ar.Post("/invitations", h.HandleInvite)
		ar.Delete("/invitations/{id}", h.HandleRevokeInvitation)
	})
}
