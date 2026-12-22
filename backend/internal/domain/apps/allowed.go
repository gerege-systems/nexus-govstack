/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The apps a workspace is allowed.
//
// An administrator sets it per workspace (registry.tenant_app_access, migration
// 00165): every app, which is what a workspace without a row has, or the
// list an operator chose. An app outside the list is, for that workspace,
// an app this deployment does not have — the store does not offer it, install
// and enable refuse it, the gate closes it, the menu leaves it out and the
// default-app sweep passes it over. The installation row and the app's data are
// left alone, so allowing the app again brings everything back as it was.
//
// One rule in SQL (allowedSQL) for the queries that already read
// app_installations, and the same rule in Go (allowance) for the decisions made
// over the catalogue; both read the same rows. Both also hold who an administrator
// opened each app to (./audience.go).

// ErrAppNotAllowed is an install, upgrade or enable of an app an administrator has
// not allowed this workspace.
var ErrAppNotAllowed = errors.New("this workspace is not allowed that app")

// allowedSQL is true when the app in column appColumn is allowed the workspace in
// workspaceColumn. Spliced into a query; both arguments are column references or
// placeholders written in this package, never input.
//
// A core app (CoreApps) is always allowed: it is every workspace's, so
// neither the deployment's list nor who an app was opened to keeps it out — not
// at the sweep that installs it, and not at the gate, the menu or the store
// that read the installation afterwards. Without that, a workspace whose
// list leaves the core app out had it installed and still answered 403.
func allowedSQL(workspaceColumn, appColumn string) string {
	rule := `NOT EXISTS (SELECT 1 FROM registry.workspace_app_access acc
	                     WHERE acc.workspace_id = ` + workspaceColumn + `
	                       AND NOT (` + appColumn + ` = ANY(acc.app_ids)))
	        AND ` + orgAudienceSQL(workspaceColumn, appColumn)
	if core := coreArraySQL(); core != "" {
		return `(` + appColumn + ` = ANY(` + core + `) OR (` + rule + `))`
	}
	return rule
}

// coreAppID is the shape an app id has (catalog ids), checked before one is
// written into SQL as a literal.
var coreAppID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// coreArraySQL is CoreApps as an SQL array literal, or empty when there are
// none. The ids are the code's (platform.Options.CoreApps) and an operator's
// (registry.core_apps, chosen from the catalogue), never a request's; an id of
// another shape is left out rather than quoted.
func coreArraySQL() string {
	var ids []string
	for _, id := range coreIDs() {
		if coreAppID.MatchString(id) {
			ids = append(ids, "'"+id+"'")
		}
	}
	if len(ids) == 0 {
		return ""
	}
	return "ARRAY[" + strings.Join(ids, ",") + "]::text[]"
}

// allowance is what a workspace may have: its list (nil for every app)
// less what an administrator keeps from it.
type allowance struct {
	list   []string
	closed map[string]bool
}

// has reports whether the workspace may have appID. A core app it always may.
func (a allowance) has(appID string) bool {
	return IsCore(appID) || !a.closed[appID] && (a.list == nil || slices.Contains(a.list, appID))
}

// AllowedApps is what the workspace may have.
func (ai *AppInstaller) AllowedApps(ctx context.Context, workspaceID string) (allowance, error) {
	if workspaceID == "" {
		return allowance{}, nil
	}
	closed, err := ai.closedTo(ctx, "workspace_ids", workspaceID)
	if err != nil {
		return allowance{}, err
	}
	var ids []string
	err = ai.db.QueryRow(ctx,
		`SELECT app_ids FROM registry.workspace_app_access WHERE workspace_id = $1`, workspaceID).Scan(&ids)
	if errors.Is(err, pgx.ErrNoRows) {
		return allowance{closed: closed}, nil
	}
	if err != nil {
		return allowance{}, fmt.Errorf("read the apps allowed to a workspace: %w", err)
	}
	if ids == nil {
		// A row with an empty list allows nothing, which is not what nil says.
		ids = []string{}
	}
	return allowance{list: ids, closed: closed}, nil
}

// requireAllowed refuses every app of an install order the workspace is not
// allowed — the dependencies too, since installing them is what the order does.
func (ai *AppInstaller) requireAllowed(ctx context.Context, workspaceID string, appIDs ...string) error {
	allowed, err := ai.AllowedApps(ctx, workspaceID)
	if err != nil {
		return err
	}
	for _, id := range appIDs {
		if !allowed.has(id) {
			return fmt.Errorf("%w: %s", ErrAppNotAllowed, id)
		}
	}
	return nil
}

// errNotAllowedMessage is what the store answers with 403. It names the
// platform's administrators because they are who can change it (/admin): the workspace's administrator
// asking their own settings would find nothing to switch.
const errNotAllowedMessage = "this app is not allowed for your workspace; the platform operator decides which apps it may have"

// WorkspaceApp is one app a workspace could have on this deployment,
// as the deployment's allowed-apps list draws it.
type WorkspaceApp struct {
	ID   string
	Slug string
	Name string
	// Default is one of the distribution's DefaultApps, which every
	// workspace receives without asking — unless it is not allowed.
	Default bool
}

// WorkspaceApps is the workspace store's own list — the catalogue
// narrowed to the workspace surface and to what this binary can run — so the
// admin screen offers to allow exactly what a workspace could install.
func (h *Handlers) WorkspaceApps(locale string) []WorkspaceApp {
	apps := orgStoreApps(h.installer.GetCatalog())
	out := make([]WorkspaceApp, 0, len(apps))
	for _, app := range apps {
		if !runnableHere(app) {
			continue
		}
		out = append(out, WorkspaceApp{
			ID: app.ID, Slug: app.Slug, Name: app.Localized(locale).Name,
			Default: slices.Contains(DefaultApps, app.ID),
		})
	}
	return out
}
