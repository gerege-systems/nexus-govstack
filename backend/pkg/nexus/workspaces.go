/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"errors"
)

// ErrListedWorkspaceNotFound is what Workspaces returns for an id or slug that
// is not a listed workspace. Unlisted and nonexistent look the same on purpose.
var ErrListedWorkspaceNotFound = errors.New("nexus: no such listed workspace")

// Workspace is a listed workspace as an app names it.
type Workspace struct{ ID, Slug, Name string }

// Workspaces finds the workspaces the platform lists publicly, so an app
// can offer one as somewhere to send something. Unlike the join directory it
// does not leave out those the caller already belongs to.
type Workspaces interface {
	// Find is the listed workspace with this slug: a workspace (not a home),
	// not suspended, not being deleted, not a sandbox, join policy not "closed".
	Find(ctx context.Context, slug string) (Workspace, error) // ErrListedWorkspaceNotFound otherwise
	// Search is up to limit (1..50) listed workspaces whose name or slug matches q.
	Search(ctx context.Context, q string, limit int) ([]Workspace, error)
	// ByID is the same listed workspace by id, for a name shown later.
	ByID(ctx context.Context, id string) (Workspace, error)
}

// Orgs returns the workspace lookup this deployment provides.
func Orgs() (Workspaces, error) { return Capability[Workspaces]() }
