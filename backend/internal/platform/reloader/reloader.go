/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package reloader is the half that kernel/settings, kernel/flags and
// kernel/credentials had each written out for themselves: a table read into
// memory, re-read on a timer, re-read and announced after an administrator's write, and
// re-read when another replica announces one.
//
// Each store keeps its own table, its own Load and its own public methods; the
// methods that were identical in all three are a Reloader each store embeds,
// and the declared-in-Go list settings and credentials both keep is a Registry.
package reloader

import (
	"context"
	"log/slog"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
)

// Interval is how far memory may trail the table on a replica nobody told:
// the timer's period.
const Interval = 30 * time.Second

// reloadTimeout bounds one timed or bus-triggered reload.
const reloadTimeout = 10 * time.Second

// Reloader re-reads one store.
type Reloader struct {
	name       string // log prefix: "settings", "flags", "credentials"
	job        string // the refresh job's name, for async.Every
	load       func(context.Context) error
	invalidate func()
}

// New builds the reloader for a store whose Load is load. name prefixes its log
// lines and job names its refresh goroutine.
func New(name, job string, load func(context.Context) error) *Reloader {
	return &Reloader{name: name, job: job, load: load}
}

// OnChange registers what to call after a write, so the other replicas reload
// rather than waiting out their own timer.
func (r *Reloader) OnChange(notify func()) { r.invalidate = notify }

// Reload re-reads, reporting a failure without taking the process with it: the
// values already in memory are a better answer than none.
func (r *Reloader) Reload(ctx context.Context) {
	if err := r.load(ctx); err != nil {
		slog.Warn(r.name+": could not reload", "error", err)
	}
}

// StartRefresh keeps memory within Interval of the table.
func (r *Reloader) StartRefresh(ctx context.Context) {
	async.Every(ctx, r.job, Interval, func(ctx context.Context) error {
		refreshCtx, cancel := context.WithTimeout(ctx, reloadTimeout)
		defer cancel()
		r.Reload(refreshCtx)
		return nil
	})
}

// Changed is called after a write commits: reload here, then tell the others.
//
// Both halves matter and for different reasons: the reload is what makes the
// value this process uses the value that was just set — without it the replica
// that performed the write is the last one to honour it, up to a refresh
// interval later — and the invalidate is what tells the others.
func (r *Reloader) Changed(ctx context.Context) {
	r.Reload(ctx)
	if r.invalidate != nil {
		r.invalidate()
	}
}

// InvalidatePrefix is the cache bus's call. The prefix is ignored: a store's
// values are read together, so "something changed" is as fine-grained as it
// needs to be.
func (r *Reloader) InvalidatePrefix(string) {
	ctx, cancel := context.WithTimeout(context.Background(), reloadTimeout)
	defer cancel()
	r.Reload(ctx)
}
