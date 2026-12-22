/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ----------------------------------------------------------------- database

// DB is the database as a module sees it.
//
// It is pgx's own shape rather than an abstraction over it, and deliberately:
// this platform is committed to pgx and hand-written SQL, and an interface that
// hid the driver would either leak it back through the row types or force every
// module to translate between two vocabularies for no benefit. `*pgxpool.Pool`
// satisfies this as it is.
//
// What the interface buys, then, is not portability but honesty about the
// contract: the platform hands a module a handle with these four methods, and a
// module cannot reach past it to the pool's configuration, its statistics or
// its Close.
//
// Every query is workspace-scoped by row-level security, decided from the workspace
// on the connection rather than from anything the module passes — see
// internal/platform/dbguard. A module that forgets a WHERE workspace_id still
// cannot read another workspace's rows.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
	// BeginTx is here for one option in particular: pgx.ReadOnly. A module that
	// means "this cannot write" should be able to say so to the database rather
	// than only to the compiler — the report engine opens every run this way,
	// and a statement timeout needs a transaction to be SET LOCAL in anyway.
	BeginTx(ctx context.Context, options pgx.TxOptions) (pgx.Tx, error)
}

// --------------------------------------------------------------- permissions

// ErrForbidden is the refusal a permission check produces.
var ErrForbidden = errors.New("forbidden: insufficient permissions")

// PermissionStore answers what a person may do in a workspace.
//
// The implementation is the platform's — it reads roles, caches per workspace and
// is invalidated across replicas. A module holds one and asks it.
type PermissionStore interface {
	GetUserPermissions(ctx context.Context, workspaceID, userID string) (map[string]bool, error)
}

// RequirePermission is middleware that refuses a request the caller has no
// right to make.
//
// A workspace administrator passes without a lookup. That is not a shortcut around
// the check: the administrator role is defined as holding every permission in
// its workspace, so asking the store would return true for all of them, and
// a per-request query to learn that is a query with a known answer. The one
// exception is a RootOnly permission (IsRootOnly): the administrator role does
// not hold it, so the store is asked.
func RequirePermission(store PermissionStore, permissionCode string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		check := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims, err := UserFromContext(r.Context())
			if err != nil {
				Error(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if claims.IsAdmin && !IsRootOnly(permissionCode) {
				next.ServeHTTP(w, r)
				return
			}
			permissions, err := store.GetUserPermissions(r.Context(), claims.WorkspaceID, claims.UserID)
			if err != nil || !permissions[permissionCode] {
				Error(w, http.StatusForbidden, "forbidden: permission "+permissionCode+" required")
				return
			}
			next.ServeHTTP(w, r)
		})
		// The same handler, carrying what it asks for: this is how a route
		// says which permission it needs (RouteAccessOf).
		return &accessHandler{Handler: check, access: RouteAccess{Permissions: []string{permissionCode}}}
	}
}

// IsRootOnly reports whether a compiled module declares code RootOnly: a
// permission only the workspace's root holds, which being its administrator
// does not imply. A module that checks permissions itself and lets an
// administrator through without asking must ask this first.
func IsRootOnly(code string) bool {
	for _, m := range List() {
		for _, p := range m.Permissions() {
			if p.Code == code && p.RootOnly {
				return true
			}
		}
	}
	return false
}
