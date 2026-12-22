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
)

// ------------------------------------------------------------------ context

// contextKey is unexported so nothing outside this package can write the values
// below. A module reads who the caller is; deciding it is the platform's, and a
// context key another package could construct would make that a suggestion.
type contextKey string

// ErrWorkspaceMissing is returned when a context carries no acting workspace.
var ErrWorkspaceMissing = errors.New("workspace context is missing")

// ErrUnauthenticated is returned when a context carries no caller.
var ErrUnauthenticated = errors.New("unauthenticated")

// UserClaims is who the platform decided the caller is.
//
// A module reads this and never builds one: it is written by the session
// middleware from a session row, and a claim a handler could invent is not a
// claim.
type UserClaims struct {
	UserID      string `json:"user_id"`
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	// Name is the caller's own display name, so an app can show who wrote what without reading users. It is
	// empty on the SDK host path (pkg/appsdk/modulehost) and for callers without a
	// session (API keys).
	Name    string `json:"name,omitempty"`
	IsAdmin bool   `json:"is_admin"`
	// AllowedWorkspaceIDs is every workspace this session reads across, and
	// WorkspaceID is always among them. Empty means only WorkspaceID, which is what
	// every session is until somebody asks for more.
	//
	// IsAdmin is deliberately not widened with it: being an administrator is a
	// role held in one workspace, and holding it in the parent says nothing
	// about the subsidiary.
	AllowedWorkspaceIDs []string `json:"allowed_workspace_ids,omitempty"`
}

// WithWorkspaceID injects the acting workspace into a context.
//
// Exported because the platform sets it and because a test needs to; a module
// calling this in a handler is a module deciding which workspace it is
// acting for, which is the one thing workspace isolation is.
func WithWorkspaceID(ctx context.Context, workspaceID string) context.Context {
	return context.WithValue(ctx, workspaceIDKey, workspaceID)
}

// WithAllowedWorkspaces records the workspaces this request may read across.
//
// The caller is expected to have taken the list from the session row, which is
// the only place it is written and only after the same membership check that
// decides the acting workspace. Never build it from something a request said.
func WithAllowedWorkspaces(ctx context.Context, workspaceIDs []string) context.Context {
	if len(workspaceIDs) == 0 {
		return ctx
	}
	return context.WithValue(ctx, allowedKey, workspaceIDs)
}

// AllowedWorkspaces returns the workspaces this request may read across, which
// is always at least the one it is acting in.
//
// Handlers that mean "this workspace" should keep using RequireTenant. This
// is for the few lists that are deliberately a group view.
func AllowedWorkspaces(ctx context.Context) []string {
	current, _ := ctx.Value(workspaceIDKey).(string)
	set, _ := ctx.Value(allowedKey).([]string)
	if len(set) == 0 {
		if current == "" {
			return nil
		}
		return []string{current}
	}
	return set
}

// WithoutWorkspace strips the workspace from a context, putting the caller back on
// the platform path — outside the row-level policies.
//
// It is for the handful of questions that are genuinely about a person rather
// than about a workspace. Reach for it only where crossing workspaces is the
// point, and never with an id that arrived from a request without a membership
// check behind it.
//
// It clears the person scope as well, and that is the whole reason the two live
// in one file. "Which workspaces does this account belong to" is asked by
// the workspace switcher, and it is asked most urgently by somebody who has
// just been accepted into their first one — a person still signed in with no
// workspace, whose connection is bound to the workspace role with no workspace, where
// a query about memberships matches nothing. Leaving the scope set would answer
// "none" to the one question whose answer had just changed.
func WithoutWorkspace(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, allowedKey, []string(nil))
	ctx = context.WithValue(ctx, userScopeKey, false)
	return context.WithValue(ctx, workspaceIDKey, "")
}

// WithUserScope marks a request as one person acting for themselves, with no
// workspace in play.
//
// The platform's session middleware sets it, and only when a resolved session
// carries no workspace. What it buys is the difference between two things that
// look identical in a context — "nobody is signed in" and "somebody is signed
// in and belongs to no workspace" — which must not be bound to the database
// the same way. The first is the platform path and sees everything; the second
// is the least privileged caller on the system and is bound to the workspace role
// with no workspace, where every workspace policy refuses and only the rows keyed
// on the person themselves are readable.
func WithUserScope(ctx context.Context) context.Context {
	return context.WithValue(ctx, userScopeKey, true)
}

// IsUserScoped reports whether ctx was marked by WithUserScope.
func IsUserScoped(ctx context.Context) bool {
	scoped, _ := ctx.Value(userScopeKey).(bool)
	return scoped
}

// WorkspaceID extracts the acting workspace from a context.
//
// Handlers should reach for RequireTenant instead. This is for callers that
// have a context but no ResponseWriter to answer on.
func WorkspaceID(ctx context.Context) (string, error) {
	workspaceID, ok := ctx.Value(workspaceIDKey).(string)
	if !ok || workspaceID == "" {
		return "", ErrWorkspaceMissing
	}
	return workspaceID, nil
}

// WorkspaceOf is WorkspaceID with the error dropped: a context carrying no
// workspace answers "", which a query filters to nothing. The two-value form
// belongs in a handler, which has somewhere to send a 400.
func WorkspaceOf(ctx context.Context) string {
	workspaceID, _ := WorkspaceID(ctx)
	return workspaceID
}

// RequireWorkspace resolves the caller's workspace, or answers 401 and reports
// false. A handler that gets false has already had its response written and
// must return.
//
// This is not middleware, and there is deliberately none: what guards a request
// is the session middleware, the only thing that puts a workspace into the
// context, and the app gate, which refuses the request when this fails.
func RequireWorkspace(w http.ResponseWriter, r *http.Request) (string, bool) {
	workspaceID, err := WorkspaceID(r.Context())
	if err != nil {
		Error(w, http.StatusUnauthorized, "unauthorized")
		return "", false
	}
	return workspaceID, true
}

// WithUser injects the caller's claims into a context. The platform's session
// middleware is what calls this.
func WithUser(ctx context.Context, claims UserClaims) context.Context {
	return context.WithValue(ctx, userContextKey, claims)
}

// UserFromContext returns who the platform decided the caller is.
//
// Claims with no user id count as absent. A zero-valued UserClaims reaching a
// handler would otherwise read as "an authenticated person whose id is the
// empty string", and every query scoped to that id would quietly match nothing
// instead of refusing.
func UserFromContext(ctx context.Context) (UserClaims, error) {
	claims, ok := ctx.Value(userContextKey).(UserClaims)
	if !ok || claims.UserID == "" {
		return UserClaims{}, ErrUnauthenticated
	}
	return claims, nil
}

const (
	workspaceIDKey contextKey = "workspace_id"
	// allowedKey carries every workspace the caller's session is active in.
	//
	// workspaceIDKey stays the one they are acting in — the workspace a new row
	// is written into. This is the wider set they may read across, and it is
	// empty for almost every session.
	allowedKey     contextKey = "allowed_workspace_ids"
	userContextKey contextKey = "authenticated_user"
	// userScopeKey says the caller is a person with no workspace, which is
	// a different thing from an absent workspace: see WithUserScope.
	userScopeKey contextKey = "person_scope"
)
