/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The core apps an administrator chose.
 *
 * CoreApps is what the code says; registry.core_apps (migration 00196) is what
 * an administrator says, and a core app is either. The stored list is held in
 * memory so IsCore stays a lookup: every sweep reads it again first, the
 * replica that took the change sweeps the moment it changes, and every other replica
 * follows within DefaultSweepInterval.
 */

package apps

import (
	"context"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
)

// listedCore is registry.core_apps as last read; nil until the first read.
var listedCore atomic.Pointer[[]string]

// coreIDs is every core app: the code's, then an administrator's.
func coreIDs() []string {
	out := slices.Clone(CoreApps)
	if listed := listedCore.Load(); listed != nil {
		for _, id := range *listed {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// LoadCoreApps reads the deployment's core apps. A failure keeps the last list.
func (ai *AppInstaller) LoadCoreApps(ctx context.Context) error {
	rows, err := ai.db.Query(ctx, `SELECT app_id FROM registry.core_apps ORDER BY app_id`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	listedCore.Store(&ids)
	return nil
}

// DefaultSweepInterval is how often the default and core apps are put where
// they are missing: in a workspace founded since the last sweep, and on
// every replica after an administrator changed the core list.
const DefaultSweepInterval = time.Minute

// StartDefaultSweep keeps the default and core apps installed in every
// workspace, in either catalogue mode: a file-mode instance otherwise swept
// only at startup, so a workspace founded after a deploy had none of them
// until the next one.
func (h *Handlers) StartDefaultSweep(ctx context.Context) {
	async.Every(ctx, "default-apps-sweep", DefaultSweepInterval, func(ctx context.Context) error {
		h.sweepDefaults(ctx)
		return nil
	})
}

// CoreAppsChanged is called after an administrator changed the core list: this
// replica sweeps now rather than within the minute.
func (h *Handlers) CoreAppsChanged() {
	async.Go("core-apps-changed", func() { h.sweepDefaults(context.Background()) })
}

func (h *Handlers) sweepDefaults(parent context.Context) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	if err := h.installer.EnsureDefaultApps(ctx); err != nil {
		slog.Error("could not install the default and core apps", "error", err)
		return
	}
	// A core app gained or lost changes what every workspace may open.
	h.bus.Invalidate(GateCacheName, "")
}
