/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
)

// How the API's connection pool is sized and bounded.
//
// The sizes were constants, and nothing bounded a statement or an open
// transaction: one query that never returns, or a transaction left open by a
// handler that returned early, held a connection until the pool of 25 ran out.
// The two timeouts are session defaults set when a connection is made. Code
// that needs longer says so for its own transaction — the reporting engine's
// SET LOCAL statement_timeout overrides this default for exactly its query.
// A third session default, lock_timeout, is not a setting: see poolLockTimeout.
type poolSettings struct {
	maxConns         int32
	minConns         int32
	statementTimeout time.Duration
	idleInTxTimeout  time.Duration
}

// maxPoolConns bounds DB_MAX_CONNS. Two slots run at once during a rollout, and
// Postgres's own max_connections defaults to 100: a larger pool than this is a
// typo, not a sizing decision, and it fails at connect time under load instead
// of here.
const maxPoolConns = 200

// poolLockTimeout bounds how long one statement on a pooled connection queues
// for a lock — a row another transaction holds, an advisory lock, a table a
// migration is altering.
//
// statement_timeout already ends such a wait, but as a cancelled statement
// (57014) that reads like a slow query. With lock_timeout below it, a statement
// that spent its time queueing fails as 55P03 instead, and five seconds
// sooner. It is the bound migrations give themselves (appinstall's
// migrationLockTimeout, pkg/migrate) and deliberately not a shorter one: a
// reader queued behind a migration's ALTER started waiting after the ALTER
// did, so it is still inside its own ten seconds when the migration gives up
// and lets it through.
//
// It also holds where statement_timeout does not: with DB_STATEMENT_TIMEOUT=0,
// and inside a transaction that raised statement_timeout for its own long
// work. A constant, not a variable of the environment: code that has to wait
// longer for a lock says so with SET LOCAL lock_timeout in its transaction.
const poolLockTimeout = 10 * time.Second

// defaultJobPoolConns is the ceiling of the job pool: the second, small pool
// the background work that pins a connection for a whole run takes it from —
// a module job's lock (modulejobs), the legacy e-ID password sweep and the
// catalogue auto-update. On the request pool, a distribution with many module
// jobs running at once held that many of its connections for as long as the
// jobs ran, and the requests waiting behind them were what a user saw.
//
// With the jobs on their own pool they wait for each other instead: a sixth
// job that wants a lock while five hold one starts when the first finishes.
// DB_JOB_MAX_CONNS raises it for a deployment with more concurrent jobs than
// that. The connections a job's own work opens still come from the request
// pool; only the pinned one moves.
const defaultJobPoolConns = 5

func defaultPoolSettings() poolSettings {
	return poolSettings{
		maxConns:         25,
		minConns:         5,
		statementTimeout: 15 * time.Second,
		idleInTxTimeout:  30 * time.Second,
	}
}

// poolSettingsFromEnv reads DB_MAX_CONNS, DB_MIN_CONNS, DB_STATEMENT_TIMEOUT
// and DB_IDLE_IN_TX_TIMEOUT. Unset keeps the default; a value that does not
// parse refuses to start rather than falling back quietly. A timeout of 0
// turns that bound off, which is Postgres's own meaning of 0.
func poolSettingsFromEnv(getenv func(string) string) (poolSettings, error) {
	s := defaultPoolSettings()
	if raw := strings.TrimSpace(getenv("DB_MAX_CONNS")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 || n > maxPoolConns {
			return s, fmt.Errorf("DB_MAX_CONNS must be an integer from 1 to %d, got %q", maxPoolConns, raw)
		}
		s.maxConns = int32(n)
	}
	if raw := strings.TrimSpace(getenv("DB_MIN_CONNS")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 0 {
			return s, fmt.Errorf("DB_MIN_CONNS must be a non-negative integer, got %q", raw)
		}
		s.minConns = int32(n)
	}
	if s.minConns > s.maxConns {
		return s, fmt.Errorf("DB_MIN_CONNS (%d) exceeds DB_MAX_CONNS (%d)", s.minConns, s.maxConns)
	}
	var err error
	if s.statementTimeout, err = durationFromEnv(getenv, "DB_STATEMENT_TIMEOUT", s.statementTimeout); err != nil {
		return s, err
	}
	if s.idleInTxTimeout, err = durationFromEnv(getenv, "DB_IDLE_IN_TX_TIMEOUT", s.idleInTxTimeout); err != nil {
		return s, err
	}
	return s, nil
}

// forJobs is the job pool's settings: the same session bounds as s, sized by
// DB_JOB_MAX_CONNS (defaultJobPoolConns when unset) and opening nothing until a
// job asks — the jobs start after the guard's probe, and a connection made
// before then would be one nobody needed.
func (s poolSettings) forJobs(getenv func(string) string) (poolSettings, error) {
	jobs := s
	jobs.maxConns, jobs.minConns = defaultJobPoolConns, 0
	if raw := strings.TrimSpace(getenv("DB_JOB_MAX_CONNS")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 1 || n > maxPoolConns {
			return jobs, fmt.Errorf("DB_JOB_MAX_CONNS must be an integer from 1 to %d, got %q", maxPoolConns, raw)
		}
		jobs.maxConns = int32(n)
	}
	return jobs, nil
}

// newPoolConfig is how each of the process's pools is configured: from one
// DATABASE_URL, with the same session defaults, the same workspace binding — one
// guard, so a probe that switches it on switches it on for both — and the same
// tracing. Only the size differs between them, which is the point of building
// both here: a job pool that missed lock_timeout or the binding would be a
// connection outside the rules every other one keeps.
func newPoolConfig(dbURL string, s poolSettings, guard *dbguard.Guard) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse db url: %w", err)
	}
	s.apply(cfg)
	cfg.MaxConnIdleTime = 15 * time.Minute
	// Bind every pooled connection to the workspace its caller is acting for, so
	// the row-level policies from migration 00029 apply. Installed before the
	// pool exists because it is a property of how connections are handed out;
	// it stays dormant until Probe confirms the database can enforce it.
	guard.Install(cfg)
	// A span per query, so a slow request shows which statement it waited on
	// rather than a gap between two spans. Also dormant without tracing.
	telemetry.InstrumentPool(cfg)
	return cfg, nil
}

func durationFromEnv(getenv func(string) string, name string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 || (d > 0 && d < time.Millisecond) {
		return fallback, fmt.Errorf("%s must be a duration of at least 1ms, or 0 to disable, got %q", name, raw)
	}
	return d, nil
}

// apply writes the settings onto a pool configuration. The timeouts travel as
// connection parameters, so they cost nothing per query. Module migrations run
// on a connection of their own that overrides two of them (appinstall's
// migrationConnConfig); the platform's migrations never use this pool.
func (s poolSettings) apply(cfg *pgxpool.Config) {
	cfg.MaxConns = s.maxConns
	cfg.MinConns = s.minConns
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = strconv.FormatInt(s.statementTimeout.Milliseconds(), 10)
	cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = strconv.FormatInt(s.idleInTxTimeout.Milliseconds(), 10)
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = strconv.FormatInt(poolLockTimeout.Milliseconds(), 10)
}
