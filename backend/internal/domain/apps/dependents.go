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
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// ErrHasDependents refuses switching off an app that other apps, installed and
// switched on in the same workspace, declare as a dependency.
//
// Installing resolves dependencies (ResolveInstallOrder) and brings them
// along; switching one off afterwards used to be allowed regardless, and left
// the app that needed it running against a base whose routes, tables and
// permissions the gate now closes. The refusal names the apps, so the
// administrator knows what to switch off first.
var ErrHasDependents = errors.New("apps that are switched on need this app")

// DependentsError is ErrHasDependents with the apps that need it: every app
// that depends on it, directly or through another app, and is installed and
// switched on in the workspace, in id order.
type DependentsError struct {
	App        string
	Dependents []catalog.CatalogApp
}

func (e *DependentsError) Error() string {
	ids := make([]string, len(e.Dependents))
	for i, app := range e.Dependents {
		ids[i] = app.ID
	}
	return fmt.Sprintf("%s: %s is needed by %s", ErrHasDependents, e.App, strings.Join(ids, ", "))
}

func (e *DependentsError) Unwrap() error { return ErrHasDependents }

// dependentsOf is every catalogue app that needs appID, directly or through
// another app, in id order. It reads the same manifest dependencies the
// install path resolves (NewDependencyGraph), the other way round.
func dependentsOf(apps []catalog.CatalogApp, appID string) []catalog.CatalogApp {
	neededBy := map[string][]catalog.CatalogApp{}
	for _, app := range apps {
		for _, dep := range app.Manifest.Dependencies {
			neededBy[dep.ID] = append(neededBy[dep.ID], app)
		}
	}
	seen := map[string]bool{appID: true}
	var out []catalog.CatalogApp
	for queue := []string{appID}; len(queue) > 0; queue = queue[1:] {
		for _, app := range neededBy[queue[0]] {
			if seen[app.ID] {
				continue
			}
			seen[app.ID] = true
			out = append(out, app)
			queue = append(queue, app.ID)
		}
	}
	slices.SortFunc(out, func(a, b catalog.CatalogApp) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// refuseWhileNeeded returns a *DependentsError when an app that needs target is
// installed and switched on for the workspace. An installed app that is switched
// off does not hold its dependency: it is not running.
func (ai *AppInstaller) refuseWhileNeeded(ctx context.Context, workspaceID string, target catalog.CatalogApp) error {
	candidates := dependentsOf(ai.GetCatalog(), target.ID)
	if len(candidates) == 0 {
		return nil
	}
	ids := make([]string, len(candidates))
	for i, app := range candidates {
		ids[i] = app.ID
	}
	rows, err := ai.db.Query(ctx,
		`SELECT app_id FROM workspace.app_installations
		  WHERE workspace_id = $1::uuid AND enabled AND app_id = ANY ($2::text[])`, workspaceID, ids)
	if err != nil {
		return fmt.Errorf("read the apps that need %s: %w", target.ID, err)
	}
	enabled, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("read the apps that need %s: %w", target.ID, err)
	}
	var running []catalog.CatalogApp
	for _, app := range candidates {
		if slices.Contains(enabled, app.ID) {
			running = append(running, app)
		}
	}
	if len(running) == 0 {
		return nil
	}
	return &DependentsError{App: target.Slug, Dependents: running}
}

// dependentsConflict answers a refused switch-off: 409, a sentence that names
// the apps to switch off first, in the caller's language where the catalogue
// has it, and the same apps as slugs a store screen can link to.
func dependentsConflict(w http.ResponseWriter, r *http.Request, needed *DependentsError) {
	locale := config.LocaleFromRequest(r)
	names := make([]string, len(needed.Dependents))
	dependents := make([]map[string]string, len(needed.Dependents))
	for i, app := range needed.Dependents {
		name := app.Localized(locale).Name
		if name == "" {
			name = app.Slug
		}
		names[i] = name
		dependents[i] = map[string]string{"slug": app.Slug, "name": name}
	}
	httpx.JSON(w, http.StatusConflict, map[string]any{
		"error": "this app cannot be switched off while apps that need it are switched on: " +
			strings.Join(names, ", ") + "; switch those off first",
		"code":       "app_has_dependents",
		"dependents": dependents,
	})
}
