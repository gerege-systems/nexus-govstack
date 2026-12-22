/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"log/slog"

	manifest "github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// A deployment's own apps beside the App Store's (docs/APPS.md).
//
// A platform may have local apps: ones it carries itself and serves only its
// own workspaces and people, until — if ever — it sends them to the App
// Store. They come from the bundled catalogue file. A registry, when one is configured, used to replace them
// outright; now its catalogue is joined to them, and where both name the same
// id the registry's wins: that is the app once it has been published.

// withLocal joins the deployment's own apps to apps.
func (p *Provider) withLocal(apps []manifest.CatalogApp) []manifest.CatalogApp {
	p.bundledOnce.Do(func() {
		if p.cfg.FilePath == "" {
			return
		}
		bundled, err := LoadFile(p.cfg.FilePath, p.cfg.PlatformVersion)
		if err != nil {
			slog.Warn("catalog: the bundled file could not be read for its local apps", "path", p.cfg.FilePath, "error", err)
			return
		}
		p.bundled = bundled
	})
	local := p.bundled

	seen := make(map[string]bool, len(apps))
	for _, app := range apps {
		seen[app.ID] = true
	}
	// Never nil, even with nothing to join: remember stores this, and ListApps
	// reads a nil catalogue as one that has not been loaded. A deployment that
	// carries no apps has a loaded, empty catalogue.
	out := make([]manifest.CatalogApp, 0, len(apps)+len(local))
	out = append(out, apps...)
	for _, app := range local {
		if !seen[app.ID] {
			seen[app.ID] = true
			out = append(out, app)
		}
	}
	return out
}
