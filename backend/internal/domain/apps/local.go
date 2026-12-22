/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"fmt"
	"slices"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"

	appcatalog "github.com/gerege-systems/nexus-govstack/backend/internal/platform/catalog"
)

// The local App Store (internal/platform/catalog/local.go).
//
// The workspace's and the person's stores offer only local apps, and install
// and enable refuse the rest — the same answer as an app this binary cannot
// run: this deployment does not have it. Taking an app out of the local store
// leaves its installations, its data, its menu and its updates alone; it only
// stops being offered.

// shipped reports whether an app is local without a row: compiled into this
// binary, or one of the distribution's default apps, which the sweeps install
// whatever the store offers.
func shipped(appID string) bool {
	if _, compiled := lookupModule(appID); compiled {
		return true
	}
	return slices.Contains(DefaultApps, appID) || slices.Contains(DefaultUserApps, appID) || IsCore(appID)
}

// localIn reports whether appID is local, given LocalApps' answer.
func localIn(local map[string]bool, appID string) bool {
	return local[appID] || shipped(appID)
}

// LocalApps is the operator's list, registry.local_apps.
func (ai *AppInstaller) LocalApps(ctx context.Context) (map[string]bool, error) {
	return appcatalog.LocalApps(ctx, ai.db)
}

// requireLocal refuses an app this deployment's store does not offer. It wraps
// notFound, the caller's own "no such app", so every handler already answers it.
func (ai *AppInstaller) requireLocal(ctx context.Context, appID string, notFound error) error {
	if shipped(appID) {
		return nil
	}
	local, err := ai.LocalApps(ctx)
	if err != nil {
		return err
	}
	if !localIn(local, appID) {
		return fmt.Errorf("%w: %s is not in this deployment's App Store", notFound, appID)
	}
	return nil
}

// Apps is the catalogue as it stands (admin.Catalog).
func (h *Handlers) Apps() []catalog.CatalogApp { return h.installer.GetCatalog() }

// Shipped reports whether an app ships with this deployment and so is always
// in its App Store (admin.Catalog).
func (h *Handlers) Shipped(appID string) bool { return shipped(appID) }
