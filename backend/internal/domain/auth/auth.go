package auth

import (
	"context"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// ErrUnauthorized is returned when a context carries no caller.
var ErrUnauthorized = nexus.ErrUnauthenticated

// UserClaims is who the platform decided the caller is.
//
// The type and its context key moved to `backend/pkg/nexus`: a module in
// another repository names the caller on nearly every handler, and it cannot
// import a package under internal/ to do it. This is an alias rather than a
// second struct, so the value the session middleware writes is the value a
// module reads — two identically shaped types would not have been.
type UserClaims = nexus.UserClaims

// HashPassword and CheckPasswordHash are kernel/security's: every password on
// the platform is hashed with the same cost, and two answers to that being
// different is not a thing to discover later.
var (
	HashPassword      = security.HashPassword
	CheckPasswordHash = security.CheckPasswordHash
	NeedsRehash       = security.NeedsRehash
)

// WithUserContext injects the caller's claims into a context.
func WithUserContext(ctx context.Context, claims UserClaims) context.Context {
	return nexus.WithUser(ctx, claims)
}

// UserFromContext returns who the platform decided the caller is.
func UserFromContext(ctx context.Context) (UserClaims, error) {
	return nexus.UserFromContext(ctx)
}

// RequireUser is UserFromContext for a handler: the caller, or a 401 already
// written — the counterpart of nexus.RequireWorkspace.
func RequireUser(w http.ResponseWriter, r *http.Request) (UserClaims, bool) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil {
		nexus.Error(w, http.StatusUnauthorized, "unauthorized")
		return UserClaims{}, false
	}
	return claims, true
}
