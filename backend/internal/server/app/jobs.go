/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/chat"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/server/modulejobs"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5/pgxpool"
)

// StartBackgroundJobs launches the periodic work app modules need. It is
// separate from NewServer so a test can build a server without spawning
// goroutines, and it returns immediately — every job runs until ctx is
// cancelled at shutdown.
// StartBackgroundJobs is given jobs, the job pool. What pins a connection for
// a whole run — a module job's lock, the legacy e-ID password sweep, the
// catalogue auto-update's lock — takes that connection from it, so those runs
// do not hold request-pool connections while they last. Everything else here,
// and the queries those runs make, stays on s.db.
func (s *Service) StartBackgroundJobs(ctx context.Context, jobs *pgxpool.Pool) {
	// First, before the catalogue sync or the sweep below can call AutoUpdate.
	s.installer.UseLockPool(jobs)
	// Spent codes and dead tokens are reclaimed on a timer. The in-memory
	// token map this replaced had no eviction at all — it only ever grew.
	// Started here, on the server's context, so it stops with the process
	// rather than sweeping a pool that shutdown has already closed.
	s.ssoProvider.StartJanitor(ctx, 15*time.Minute)
	s.eidMN.StartHousekeeping(ctx)
	// Every sign-in writes a session row and nothing else ever removes one.
	s.sessions.StartHousekeeping(ctx)
	// Once per deployment, not on a timer: e-ID accounts opened before
	// 2026-09-13 carry a password anybody holding EID_RP_SECRET can compute.
	// See accounts/eid_password.go.
	s.legacyPasswords.StartLegacyEIDPasswordSweep(ctx, jobs)
	// Abandoned identity bindings hold verified claims about somebody, so they
	// do not get to sit in the table after they stop being redeemable.
	async.Every(ctx, "identity-binding-sweep", 30*time.Minute, func(ctx context.Context) error {
		s.identity.SweepExpiredBindings(ctx)
		return nil
	}, async.RunFirst())
	// A temporary conversation is one the person asked not to keep.
	async.Every(ctx, "chat-temporary-sweep", 15*time.Minute, func(ctx context.Context) error {
		c, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		gone, err := chat.Sweep(c, s.db)
		if err != nil {
			slog.Warn("chat: could not delete expired temporary conversations", "error", err)
		} else if gone > 0 {
			slog.Info("chat: deleted expired temporary conversations", "count", gone)
		}
		return err
	}, async.RunFirst())
	// Links nobody followed have to stop being reported as outstanding, and the
	// verification trail is an audit record with a retention window, not a
	// mailing list.
	s.emailVerify.StartHousekeeping(ctx)
	// Only with a registry configured; in file mode the catalogue changes when
	// the release does and there is nothing to poll.
	s.appinstall.StartCatalogSync(ctx)

	// The publishing console's OAuth2 client, when a deployment has one.
	//
	// Here rather than in NewServer because it needs its owning workspace to
	// exist, and on a cold database that workspace is created by the seeder — which
	// runs after the server is built and before this. Registering it from
	// configuration at all is the same argument as for the built-in client: a
	// client a console cannot work without should not depend on somebody
	// remembering to create it, and a redirect URI typed into a form is a
	// redirect URI that can be typed wrongly.
	ensureCtx, cancelEnsure := context.WithTimeout(ctx, 10*time.Second)
	defer cancelEnsure()
	s.ssoProvider.EnsureConsoleClient(ensureCtx)
	// And the catalogue in hand is applied once at startup, in either mode. A
	// release that carries a new module version is a catalogue change as much
	// as a publication is, and a file-mode instance only ever sees one at a
	// deploy — where nothing else would notice it.
	sweepCtx, cancelSweep := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelSweep()
	s.appinstall.ApplyCatalogToInstallations(sweepCtx)
	// Then every minute, for the workspaces founded since and the core list.
	s.appinstall.StartDefaultSweep(ctx)

	// And only now, the periodic work a module carried in from another
	// repository.
	//
	// A distribution's modules arrive through pkg/host.Options.Modules and had
	// nowhere to say that they have work of their own to run. Nothing said so
	// while every module was a screen over a request — the first one that was
	// not is a channel whose exchange loop is the entire product:
	// without it a child installation never asks its parent for anything, and
	// what is broken is a queue that stays full rather than a route that
	// answers 500.
	//
	// After the sweep above rather than beside the platform's own jobs, and
	// that ordering is the whole of this block. The sweep is what applies a
	// module's migrations, so a module whose tables arrived with this release
	// has none of them until it returns. Started first, such a module spent
	// its first pass reporting `relation "example_peers" does not exist` six
	// times — accurate, self-healing on the next tick, and indistinguishable in
	// a log from the deployment having failed. client.gerege.mn's v1.15.0
	// rollout is where that was read.
	//
	// An optional interface rather than a seventh method on Module: a module
	// with no background work should not have to declare an empty one, and a
	// method every implementation stubs out is a method nobody reads.
	for _, module := range nexus.List() {
		if background, ok := module.(interface{ StartHousekeeping(context.Context) }); ok {
			background.StartHousekeeping(ctx)
		}
	}
	// The same modules' declared jobs (nexus.JobRunner), which unlike a
	// StartHousekeeping loop run on one replica once per period. Here for the
	// same reason: after the sweep that created their tables.
	modulejobs.Start(ctx, jobs, nexus.List())
}
