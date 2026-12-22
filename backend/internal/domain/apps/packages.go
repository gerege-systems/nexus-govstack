/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package apps: what this deployment wants the package-runner to run.
 * See docs/PACKAGES.md.
 */

package apps

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
)

// PackagesEnabled reports whether a package-runner runs beside this
// deployment. Without one a package cannot run, so the store does not offer it.
func PackagesEnabled() bool { return os.Getenv("PACKAGES_ENABLED") == "true" }

// syncPackages writes the catalogue's packages into platform.packages: the
// version the catalogue carries, and whether anybody — a workspace or a
// person — has it installed and enabled. The runner does the rest.
//
// Logged rather than returned: it follows an install that has already
// succeeded, and the next catalogue sweep writes the same rows again.
func (ai *AppInstaller) syncPackages(ctx context.Context) {
	if !PackagesEnabled() {
		return
	}
	// The platform path: it follows one workspace's or one person's
	// install, but what it writes is the deployment's, and whether anybody
	// has the app is a question across every workspace.
	ctx = dbguard.OnPlatformPath(ctx)
	apps := ai.GetCatalog()
	keep := []string{}
	for _, app := range apps {
		if !app.Manifest.IsPackage() {
			continue
		}
		manifest, err := json.Marshal(app.Manifest)
		if err != nil {
			slog.Error("packages: could not encode a manifest", "app_id", app.ID, "error", err)
			continue
		}
		keep = append(keep, app.ID)
		var wanted bool
		if err := ai.db.QueryRow(ctx, `
			INSERT INTO platform.packages (app_id, slug, wanted, desired_version, desired_manifest)
			VALUES ($1::varchar, $2,
			        EXISTS (SELECT 1 FROM workspace.app_installations WHERE app_id = $1::varchar AND enabled)
			     OR EXISTS (SELECT 1 FROM workspace.user_app_installations WHERE app_id = $1::varchar AND enabled),
			        $3, $4)
			ON CONFLICT (app_id) DO UPDATE
			   SET slug = EXCLUDED.slug, wanted = EXCLUDED.wanted,
			       desired_version = EXCLUDED.desired_version, desired_manifest = EXCLUDED.desired_manifest
			RETURNING wanted`,
			app.ID, app.Slug, app.Version, manifest).Scan(&wanted); err != nil {
			slog.Error("packages: could not record what should run", "app_id", app.ID, "error", err)
			continue
		}
		// What the runner will start under enforce and does not yet under
		// warn: said here, where an administrator can list it, because the runner
		// is a process of its own.
		if wanted && !declaresLimits(app.Manifest.Package) && !isolationEnforced() {
			ai.isolation.violation(ruleContainer, app.ID)
		}
	}
	// The same caution as provisionExternalClients: an empty catalogue is far
	// likelier a registry that answered nothing than every package withdrawn.
	if len(apps) == 0 {
		return
	}
	if _, err := ai.db.Exec(ctx,
		`UPDATE platform.packages SET wanted = FALSE WHERE wanted AND NOT (app_id = ANY($1))`, keep); err != nil {
		slog.Error("packages: could not stop the packages that left the catalogue", "error", err)
	}
}
