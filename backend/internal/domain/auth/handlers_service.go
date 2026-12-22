/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Signing in, and the two checks every signed-in request passes.
 *
 * This is the bottom of the workspace plane: nothing else in it can be reached
 * without coming through here first, and so nothing here may reach back. The
 * permission store and the federated provider are named as a shape rather than
 * imported for exactly that reason — access and ssoclient both stand on this
 * package, and an import in this direction would be a cycle.
 */

package auth

import (
	"context"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PermissionReader is what HandleMe needs of the permission store: the rights
// one person holds in one workspace. Declared here rather than imported so
// that internal/domain/access can go on standing on this package.
type PermissionReader interface {
	GetUserPermissions(ctx context.Context, workspaceID, userID string) (map[string]bool, error)
}

// EndSessionURLFunc ends the federated half of a sign-out: it answers with the
// provider's logout address and clears the hint this deployment was holding. It
// is nil on a deployment that authenticates its own people, and an empty answer
// means the provider offers no RP-initiated logout.
//
// A callback rather than the client itself, for the same reason as above: the
// seam holds both halves and is the one place that may name them together.
type EndSessionURLFunc func(w http.ResponseWriter, r *http.Request) string

// LegacyPasswordGuard is HandleLogin's question about a password that just
// verified: is it the derivable value e-ID accounts used to be opened with, and
// if so, rotate it away. internal/domain/accounts answers it; it is a port
// rather than an import because accounts stands on this package.
//
// Nil in Deps (this package built alone) is not "skip the check": New puts
// refuseDerivedShape in its place, which fails closed. The plane always wires
// accounts' real guard.
type LegacyPasswordGuard interface {
	RefuseLegacyEIDPassword(ctx context.Context, userID, email, password string) (bool, error)
	RetireLegacyEIDPassword(ctx context.Context, userID, storedHash string) (bool, error)
}

// Deps are what signing in needs from the rest of the deployment.
type Deps struct {
	DB       *pgxpool.Pool
	Sessions *SessionStore
	// Suspended is the cached "is this workspace closed" answer, and Bus is
	// how an administrator's decision (/admin) reaches every replica at once. Both are held
	// here because the check runs on the request path, on every request.
	Suspended   *memo.Cache[bool]
	Bus         *cache.Bus
	Permissions PermissionReader
	EndSession  EndSessionURLFunc
	// LegacyPasswords is accounts' guard against derivable e-ID passwords.
	LegacyPasswords LegacyPasswordGuard
}

// Handlers serve the sign-in half of the workspace plane.
type Handlers struct {
	db          *pgxpool.Pool
	sessions    *SessionStore
	suspended   *memo.Cache[bool]
	bus         *cache.Bus
	permissions PermissionReader
	endSession  EndSessionURLFunc
	legacy      LegacyPasswordGuard
}

// New builds them. It performs no I/O.
func New(deps Deps) *Handlers {
	return &Handlers{
		db:          deps.DB,
		sessions:    deps.Sessions,
		suspended:   deps.Suspended,
		bus:         deps.Bus,
		permissions: deps.Permissions,
		endSession:  deps.EndSession,
		legacy:      legacyOrRefuse(deps.LegacyPasswords),
	}
}

func legacyOrRefuse(guard LegacyPasswordGuard) LegacyPasswordGuard {
	if guard == nil {
		return refuseDerivedShape{}
	}
	return guard
}

// refuseDerivedShape is the guard when none was wired: unable to tell a
// derived e-ID password from a chosen one, it refuses every password of the
// derived shape (64 lower-case hex, accounts/eid_password.go) and retires
// nothing.
type refuseDerivedShape struct{}

func (refuseDerivedShape) RefuseLegacyEIDPassword(_ context.Context, _, _, password string) (bool, error) {
	if len(password) != 64 {
		return false, nil
	}
	for i := 0; i < len(password); i++ {
		if c := password[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false, nil
		}
	}
	return true, nil
}

func (refuseDerivedShape) RetireLegacyEIDPassword(context.Context, string, string) (bool, error) {
	return false, nil
}

// Sessions is the store the rest of the plane issues and resolves sessions
// through. One store, so that a session created by one path is seen by all of
// them.
func (h *Handlers) Sessions() *SessionStore { return h.sessions }

// Permissions reads what a member's roles grant, for a handler that branches on
// a permission rather than refusing without it.
func (h *Handlers) Permissions() PermissionReader { return h.permissions }
