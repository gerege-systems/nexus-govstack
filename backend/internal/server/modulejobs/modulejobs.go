/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package modulejobs runs the periodic work modules declare through
 * nexus.JobRunner.
 */

package modulejobs

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"regexp"
	"runtime/debug"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/flags"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

const (
	minEvery       = time.Minute
	defaultTimeout = time.Minute
	maxErrorLength = 2000 // platform.module_jobs.last_error
)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// job is a validated nexus.Job with the names the platform calls it by.
type job struct {
	nexus.Job
	appID   string
	key     string // "<app id>/<name>"
	lockKey int64
}

// Start launches every job the given modules declare, one goroutine each, until
// ctx is cancelled. A module whose list does not validate has none of its jobs
// started and says why in the log: a job that runs with a period nobody asked
// for is worse than one that visibly does not run.
//
// pool is the process's job pool. Each run pins one connection from it for its
// lock and its claim; the connections the job's Run opens come from the module's
// own handle, the request pool, as before.
func Start(ctx context.Context, pool *pgxpool.Pool, modules []nexus.Module) {
	for _, module := range modules {
		runner, ok := module.(nexus.JobRunner)
		if !ok {
			continue
		}
		jobs, err := validate(module.ID(), runner.Jobs())
		if err != nil {
			slog.Error("module jobs: refused", "app", module.ID(), "error", err)
			continue
		}
		for _, j := range jobs {
			async.Go("module-job "+j.key, func() {
				ticker := time.NewTicker(j.Every)
				defer ticker.Stop()
				for {
					tick(ctx, pool, j)
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
					}
				}
			})
		}
	}
}

func validate(appID string, declared []nexus.Job) ([]job, error) {
	seen := make(map[string]bool, len(declared))
	jobs := make([]job, 0, len(declared))
	for _, d := range declared {
		switch {
		case !namePattern.MatchString(d.Name):
			return nil, fmt.Errorf("job name %q: lowercase letters, digits, '-' and '_', at most 64", d.Name)
		case seen[d.Name]:
			return nil, fmt.Errorf("job name %q is declared twice", d.Name)
		case d.Every < minEvery:
			return nil, fmt.Errorf("job %q: Every %s is under a minute", d.Name, d.Every)
		case d.Run == nil:
			return nil, fmt.Errorf("job %q has no Run", d.Name)
		}
		seen[d.Name] = true
		if d.Timeout <= 0 {
			d.Timeout = defaultTimeout
		}
		// The claim below lets another replica take the job once nine tenths
		// of a period have passed, so a run has to be over by then.
		d.Timeout = min(d.Timeout, d.Every*9/10)
		key := appID + "/" + d.Name
		hash := fnv.New64a()
		_, _ = hash.Write([]byte("nexus.module-job:" + key))
		// #nosec G115 -- a wrap is the point: any stable 64 bits will do as a lock key
		jobs = append(jobs, job{Job: d, appID: appID, key: key, lockKey: int64(hash.Sum64())})
	}
	return jobs, nil
}

// tick runs j once if it is this replica's turn, and reports whether it ran.
//
// Two guards, because each covers what the other cannot. The session-level
// advisory lock, held on one pinned connection for the whole run, means no two
// replicas run the job at the same time — including one whose Run ignores its
// deadline. The claim on platform.module_jobs, taken under that lock, means it
// runs once per period: replicas tick at different offsets, and a lock alone
// would be taken by each of them in turn.
func tick(ctx context.Context, pool *pgxpool.Pool, j job) bool {
	// Every job crosses workspaces, if it touches them at all.
	ctx = nexus.WithoutWorkspace(ctx)
	if flags.Enabled(ctx, flags.ModuleKillSwitch(j.appID)) || flags.Enabled(ctx, flags.JobKillSwitch(j.appID, j.Name)) {
		telemetry.RecordModuleJob(j.key, "skipped", 0)
		return false
	}

	// Pinned, because pg_try_advisory_lock is session-scoped: taken on one
	// connection and released on another it does nothing at all.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		slog.Warn("module jobs: no connection for the lock", "job", j.key, "error", err)
		return false
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, j.lockKey).Scan(&locked); err != nil {
		slog.Warn("module jobs: could not take the lock", "job", j.key, "error", err)
		return false
	}
	if !locked {
		return false
	}
	defer func() {
		if err := dbguard.ReleaseSessionLock(context.WithoutCancel(ctx), conn, j.lockKey); err != nil {
			// The connection was closed, so the lock went with it rather
			// than back to the pool.
			slog.Warn("module jobs: could not release the lock", "job", j.key, "error", err)
		}
	}()

	// The database's clock on both sides, so replicas whose clocks disagree
	// still agree on whether a period has passed.
	var claimed bool
	err = conn.QueryRow(ctx, `
		INSERT INTO platform.module_jobs (job, last_started_at, last_status)
		VALUES ($1, now(), 'RUNNING')
		ON CONFLICT (job) DO UPDATE SET last_started_at = now(), last_status = 'RUNNING'
		 WHERE module_jobs.last_started_at <= now() - $2 * interval '1 millisecond'
		RETURNING true`, j.key, (j.Every * 9 / 10).Milliseconds()).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false // another replica ran it this period
	}
	if err != nil {
		slog.Warn("module jobs: could not claim the run", "job", j.key, "error", err)
		return false
	}

	started := time.Now()
	status, result, runErr := run(ctx, j)
	elapsed := time.Since(started)
	telemetry.RecordModuleJob(j.key, result, elapsed.Seconds())

	detail := ""
	if runErr != nil {
		slog.Error("module jobs: run failed", "job", j.key, "result", result, "error", runErr)
		detail = runErr.Error()
		if runes := []rune(detail); len(runes) > maxErrorLength {
			detail = string(runes[:maxErrorLength])
		}
	}
	if _, err := conn.Exec(context.WithoutCancel(ctx), `
		UPDATE platform.module_jobs
		   SET last_finished_at = now(), last_status = $2, last_error = $3, last_duration_ms = $4
		 WHERE job = $1`, j.key, status, detail, elapsed.Milliseconds()); err != nil {
		slog.Warn("module jobs: could not record the run", "job", j.key, "error", err)
	}
	return true
}

// run calls j.Run under its timeout and turns a panic into a failed run, so
// one module's bug does not stop its job for the life of the process.
func run(ctx context.Context, j job) (status, result string, err error) {
	runCtx, cancel := context.WithTimeout(ctx, j.Timeout)
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("module jobs: run panicked", "job", j.key, "panic", recovered, "stack", string(debug.Stack()))
			status, result, err = "PANIC", "panic", fmt.Errorf("panic: %v", recovered)
		}
	}()
	err = j.Run(runCtx)
	switch {
	case err == nil:
		return "OK", "ok", nil
	case errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return "TIMEOUT", "timeout", err
	default:
		return "FAILED", "error", err
	}
}
