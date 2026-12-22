/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"context"
	"errors"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func (h *Handlers) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := TokenFromRequest(r)
		if token == "" {
			httpx.Error(w, http.StatusUnauthorized, "unauthorized: missing session token")
			return
		}

		claims, err := h.sessions.Resolve(r.Context(), token)
		if err != nil {
			refuseUnresolved(w, r, err)
			return
		}

		// A suspended workspace is one nobody may act in, including the
		// people already signed in to it. Suspending revokes their sessions in
		// the same transaction, so this is the belt to that braces: a client
		// holding a token issued a moment before, or a replica whose cache is
		// a few seconds behind, is refused here.
		if h.RefuseIfSuspended(w, r, claims.WorkspaceID) {
			return
		}

		// Maintenance is checked after suspension and before anything else,
		// and only for writes: the point of a Maintenance window is that
		// people can still see what they need.
		if h.RefuseIfReadOnly(w, r, claims.WorkspaceID) {
			return
		}

		ctx := WithUserContext(r.Context(), claims)
		// The session itself, for nexus.FreshSignIn: a module asks whether
		// this sign-in is recent enough for what it is about to do, and the
		// answer is about this token. The module never reads it back.
		ctx = nexus.WithSessionToken(ctx, token)
		ctx = context.WithValue(ctx, callerTokenKey{}, token)
		ctx = nexus.WithWorkspaceID(ctx, claims.WorkspaceID)
		if claims.WorkspaceID == "" {
			// Signed in and belonging to no workspace. Without this the
			// request would be indistinguishable from an unauthenticated one —
			// both carry no workspace — and dbguard would hand the least
			// privileged caller on the platform the login role, which is
			// outside every policy. Marked here rather than on the person
			// plane's own routes because a citizen reaches more than those:
			// /me and the profile screen are served by the workspace
			// plane, through this same middleware.
			ctx = nexus.WithUserScope(ctx)
		}
		// The workspaces this session reads across, straight from the
		// session row. dbguard turns it into the policy's array; almost every
		// session carries none and behaves exactly as it always has.
		ctx = nexus.WithAllowedWorkspaces(ctx, claims.AllowedWorkspaceIDs)

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// refuseUnresolved answers a session Resolve did not return claims for.
//
// Only ErrSessionInvalid is the caller's: the token is unknown, expired, idle
// or revoked, and signing in again is the remedy. Anything else is ours — a
// full pool, a statement timeout, a database that is away — and it used to be
// answered with the same 401, which a client reads as "you were signed out":
// one slow minute in PostgreSQL sent everybody to the sign-in screen, and
// nothing on the server said why. So it is 503, which a client keeps its
// session through, and the cause is logged against the request. The cookie is
// left alone either way; the session may be perfectly good.
func refuseUnresolved(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrSessionInvalid) {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized: invalid or expired session")
		return
	}
	httpx.LogFailure(r, "could not resolve the session", err)
	httpx.Error(w, http.StatusServiceUnavailable, "the session could not be checked; try again")
}

// RequirePermission gates an endpoint on one permission of the caller's roles
// in the workspace they are acting in. An administrator passes without the
// lookup — admin holds every permission by construction, and a role grant
// that somebody revoked from the admin role would otherwise lock the one
// person who can restore it out of the screen to do it on. The exception is a
// root-only permission (nexus.IsRootOnly, the question nexus.RequirePermission
// asks too): the administrator role does not hold it, so being an
// administrator answers nothing and the store is asked.
//
// It must be layered after Middleware, like RequireAdmin, and it exists
// because RequireAdmin was the only gate the workspace plane had: every
// decision that was not strictly administrative was either admin-only or
// open, and "a manager may do this" had no way to be said.
func (h *Handlers) RequirePermission(code string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, ok := RequireUser(w, r)
			if !ok {
				return
			}
			if !claims.IsAdmin || nexus.IsRootOnly(code) {
				granted, err := h.permissions.GetUserPermissions(r.Context(), claims.WorkspaceID, claims.UserID)
				if err != nil {
					httpx.ServerError(w, r, err, "could not read the caller's permissions")
					return
				}
				if !granted[code] {
					httpx.Error(w, http.StatusForbidden, "forbidden: "+code+" required")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequirePermissionOrOwnHome is RequirePermission, except in the caller's own
// home (registry.workspaces.kind = 'personal', owned by them), where it lets them
// through. A home has no roles — nobody administers a space with one person in
// it (home_db_test.go) — so a permission gate alone would shut a person out of
// what is theirs: the developer site (/dev) registers a person's own OAuth2
// clients in their home. In a workspace the permission is still asked for.
func (h *Handlers) RequirePermissionOrOwnHome(code string) func(http.Handler) http.Handler {
	byRole := h.RequirePermission(code)
	return func(next http.Handler) http.Handler {
		gated := byRole(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, ok := RequireUser(w, r)
			if !ok {
				return
			}
			// A session acting in no workspace (person scope) is in nobody's
			// home and holds no role there: it is refused as the permission
			// gate refuses, rather than handed to queries that would be given
			// an empty workspace id and answer 500.
			if claims.WorkspaceID == "" {
				httpx.Error(w, http.StatusForbidden, "forbidden: "+code+" required")
				return
			}
			var own bool
			if err := h.db.QueryRow(r.Context(),
				`SELECT EXISTS (SELECT 1 FROM registry.workspaces
				                 WHERE id = $1::uuid AND owner_user_id = $2::uuid AND type = 'personal')`,
				claims.WorkspaceID, claims.UserID).Scan(&own); err != nil {
				httpx.ServerError(w, r, err, "could not read the caller's workspace")
				return
			}
			if own {
				next.ServeHTTP(w, r)
				return
			}
			gated.ServeHTTP(w, r)
		})
	}
}

// RequireAdminOrOwnHome is RequireAdmin, except in the caller's own home, where it lets them through:
// a home has no roles (see RequirePermissionOrOwnHome), and a person's own connectors — their Drive,
// Dropbox, Meet — are theirs to manage there. In a workspace the administrator is still asked for.
func (h *Handlers) RequireAdminOrOwnHome(next http.Handler) http.Handler {
	gated := h.RequireAdmin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := RequireUser(w, r)
		if !ok {
			return
		}
		// User scope: no workspace, so no home to be in. RequireAdmin
		// decides — it asks the claims and no database — instead of a query
		// that would be given an empty workspace id and answer 500.
		if claims.WorkspaceID == "" {
			gated.ServeHTTP(w, r)
			return
		}
		var own bool
		if err := h.db.QueryRow(r.Context(),
			`SELECT EXISTS (SELECT 1 FROM registry.workspaces
			                 WHERE id = $1::uuid AND owner_user_id = $2::uuid AND type = 'personal')`,
			claims.WorkspaceID, claims.UserID).Scan(&own); err != nil {
			httpx.ServerError(w, r, err, "could not read the caller's workspace")
			return
		}
		if own {
			next.ServeHTTP(w, r)
			return
		}
		gated.ServeHTTP(w, r)
	})
}

// RequireAdmin gates tenant-administrative endpoints. It must be layered after
// Middleware.
func (h *Handlers) RequireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := RequireUser(w, r)
		if !ok {
			return
		}
		if !claims.IsAdmin {
			httpx.Error(w, http.StatusForbidden, "forbidden: workspace administrator role required")
			return
		}
		next.ServeHTTP(w, r)
	})
}
