/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"net/http"
	"sort"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// WorkspaceTypeNone is what /api/v1/me reports for a session standing in
// no workspace: signed in, belonging to no workspace.
//
// A named value because it crosses the wire into the shell, where it decides
// which rail is drawn. Exported so the tests on both sides of that wire can
// name it rather than spelling the string twice and finding out in a browser.
const WorkspaceTypeNone = "none"

func (h *Handlers) HandleMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := RequireUser(w, r)
	if !ok {
		return
	}

	var name, email, username string
	var hasPassword, administers bool
	var createdAt time.Time
	var workspaceName, workspaceSlug, workspaceType string
	// The account's own fields, in the one read of the row this answer already
	// makes: the username the person chose (empty until they choose one),
	// whether they have a password of their own — the sign-in settings ask for
	// the current one only when there is one — and when the account was made.
	_ = h.db.QueryRow(r.Context(),
		`SELECT name, email, COALESCE(username, ''), password_set_at IS NOT NULL, created_at, is_admin AND active
		   FROM registry.users WHERE id = $1`, claims.UserID).
		Scan(&name, &email, &username, &hasPassword, &createdAt, &administers)
	// kind comes back with the name because the shell decides which of two
	// layouts to draw from it, and a second round trip for one word on the
	// request every screen makes first is a second round trip on every screen.
	if claims.WorkspaceID != "" {
		_ = h.db.QueryRow(r.Context(), `SELECT name, slug, type FROM registry.workspaces WHERE id = $1`,
			claims.WorkspaceID).Scan(&workspaceName, &workspaceSlug, &workspaceType)
	} else {
		// Signed in and standing in no workspace, which since 00094 is what
		// belonging to no workspace looks like.
		//
		// A word rather than an empty string, because the shell has to tell
		// three states apart and two of them are falsy: "the answer has not
		// arrived", "there is no workspace", and "there is one". An empty
		// string collapses the first two, and the screen it would draw for a
		// person who is merely still loading is a citizen's — briefly, on every
		// sign-in, including an administrator's.
		workspaceType = WorkspaceTypeNone
	}

	// The effective grant of every role the member holds, so a screen can hide
	// what the caller may not do. Administrators bypass the check, so their
	// list stays empty rather than enumerating the whole catalog.
	granted := make([]string, 0)
	// No workspace, no grants to read: the store would be asked about workspace "".
	if !claims.IsAdmin && claims.WorkspaceID != "" {
		if permissions, permErr := h.permissions.GetUserPermissions(r.Context(), claims.WorkspaceID, claims.UserID); permErr == nil {
			for code := range permissions {
				granted = append(granted, code)
			}
			sort.Strings(granted)
		}
	}

	var isRoot bool
	if claims.WorkspaceID != "" {
		_ = h.db.QueryRow(r.Context(), `
			SELECT EXISTS (SELECT 1 FROM workspace.members m
			                 JOIN workspace.member_roles mr ON mr.member_id = m.id
			                 JOIN workspace.roles ro ON ro.id = mr.role_id AND ro.workspace_id = m.workspace_id
			                WHERE m.workspace_id = $1 AND m.user_id = $2 AND m.active AND ro.code = 'root')`,
			claims.WorkspaceID, claims.UserID).Scan(&isRoot)
	}

	httpx.JSON(w, http.StatusOK, meResponse{
		ID:            claims.UserID,
		WorkspaceID:   claims.WorkspaceID,
		WorkspaceName: workspaceName,
		WorkspaceSlug: workspaceSlug,
		// "team", "personal", or "none" for a session standing in no
		// workspace at all.
		WorkspaceType: workspaceType,
		// A person's test workspace (migration 00164): the header marks it,
		// so a screen in test mode is never mistaken for the company's.
		Name:        name,
		Email:       email,
		Username:    username,
		HasPassword: hasPassword,
		CreatedAt:   createdAt,
		IsAdmin:     claims.IsAdmin,
		// The team's owner: the person who created it, an administrator who
		// cannot be demoted or removed, holding the root-only permissions.
		IsRoot: isRoot,
		// The deployment's administration (/api/v1/admin).
		Administers: administers,
		Permissions: granted,
		// What the platform wants to tell this person right now: a Maintenance
		// window, or an announcement an operator broadcast.
		Notices: h.Notices(r.Context(), claims.WorkspaceID),
		// Whether the rail offers the device lines' screens (edgeViews).
		EdgeViews: edgeViews(),
	})
}

// meResponse is the body of GET /api/v1/me.
//
// A struct rather than a map so that the names the shell reads are written
// once, and a test can marshal them without a database: testdata/me.json is
// this struct as it crosses the wire, and the frontend's test draws the shell
// from that same file (frontends/modern/tests/me-contract.test.tsx). "notices" used to
// go out as "Notices", so the banner it feeds was never drawn, and nothing on
// either side of the wire said so.
type meResponse struct {
	ID            string `json:"id"`
	WorkspaceID   string `json:"workspace_id"`
	WorkspaceName string `json:"workspace_name"`
	// WorkspaceSlug is the workspace's address: a workspace's screens are /org/<slug>/….
	WorkspaceSlug string    `json:"workspace_slug"`
	WorkspaceType string    `json:"workspace_type"`
	Name          string    `json:"name"`
	Email         string    `json:"email"`
	Username      string    `json:"username"`
	HasPassword   bool      `json:"has_password"`
	CreatedAt     time.Time `json:"created_at"`
	IsAdmin       bool      `json:"is_admin"`
	IsRoot        bool      `json:"is_root"`
	// Administers says the person is an administrator of the deployment
	// (registry.users.is_admin), which IsAdmin — this workspace's — is not.
	Administers bool     `json:"administers"`
	Permissions []string `json:"permissions"`
	Notices     []Notice `json:"notices"`
	EdgeViews   bool     `json:"edge_views"`
}

// edgeViews is whether the rail offers the device lines' screens: the
// setting (settings.EdgeViews) in production, always outside it — a developer looks at
// those screens without the devices.
func edgeViews() bool {
	return settings.Bool(settings.EdgeViews) || !config.IsProduction()
}
