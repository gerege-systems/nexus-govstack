package server

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

func envOf(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestPoolSettingsDefaults(t *testing.T) {
	got, err := poolSettingsFromEnv(envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got != defaultPoolSettings() {
		t.Fatalf("defaults changed: %+v", got)
	}
	if got.statementTimeout != 15*time.Second || got.idleInTxTimeout != 30*time.Second {
		t.Fatalf("unexpected default timeouts: %+v", got)
	}
}

func TestPoolSettingsFromEnv(t *testing.T) {
	got, err := poolSettingsFromEnv(envOf(map[string]string{
		"DB_MAX_CONNS": "40", "DB_MIN_CONNS": "0",
		"DB_STATEMENT_TIMEOUT": "20s", "DB_IDLE_IN_TX_TIMEOUT": "0",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := poolSettings{maxConns: 40, minConns: 0, statementTimeout: 20 * time.Second, idleInTxTimeout: 0}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
	if err != nil {
		t.Fatal(err)
	}
	got.apply(cfg)
	if cfg.MaxConns != 40 || cfg.ConnConfig.RuntimeParams["statement_timeout"] != "20000" ||
		cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] != "0" {
		t.Fatalf("not applied: max=%d params=%v", cfg.MaxConns, cfg.ConnConfig.RuntimeParams)
	}
}

func TestPoolSettingsRejectsNonsense(t *testing.T) {
	for _, env := range []map[string]string{
		{"DB_MAX_CONNS": "0"},
		{"DB_MAX_CONNS": "many"},
		{"DB_MAX_CONNS": "201"},
		{"DB_MIN_CONNS": "-1"},
		{"DB_MAX_CONNS": "4", "DB_MIN_CONNS": "5"},
		{"DB_STATEMENT_TIMEOUT": "15"},
		{"DB_STATEMENT_TIMEOUT": "-1s"},
		{"DB_IDLE_IN_TX_TIMEOUT": "10us"},
	} {
		if _, err := poolSettingsFromEnv(envOf(env)); err == nil {
			t.Errorf("%v was accepted", env)
		}
	}
	if got, err := poolSettingsFromEnv(envOf(map[string]string{"DB_MAX_CONNS": "200"})); err != nil || got.maxConns != 200 {
		t.Errorf("the upper bound itself must be accepted: %+v, %v", got, err)
	}
}

// A statement that queues for a lock gives up before statement_timeout would
// cancel it, on every pooled connection — whatever the environment says about
// the other two timeouts.
func TestPooledConnectionsBoundLockWaits(t *testing.T) {
	if statement := defaultPoolSettings().statementTimeout; poolLockTimeout >= statement {
		t.Fatalf("lock_timeout (%s) must be below the default statement_timeout (%s), or it never fires",
			poolLockTimeout, statement)
	}
	for name, env := range map[string]map[string]string{
		"the defaults":             nil,
		"both timeouts turned off": {"DB_STATEMENT_TIMEOUT": "0", "DB_IDLE_IN_TX_TIMEOUT": "0"},
	} {
		settings, err := poolSettingsFromEnv(envOf(env))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := pgxpool.ParseConfig("postgres://u:p@localhost:5432/db")
		if err != nil {
			t.Fatal(err)
		}
		settings.apply(cfg)
		if got := cfg.ConnConfig.RuntimeParams["lock_timeout"]; got != "10000" {
			t.Errorf("%s: lock_timeout = %q, want 10000 (milliseconds)", name, got)
		}
	}
}

// The parameter has to be one PostgreSQL accepts at connect time and reads the
// way it was meant: a session that reports ten seconds, not ten thousand.
func TestThePoolsLockTimeoutReachesTheSession(t *testing.T) {
	cfg, err := pgxpool.ParseConfig(testutil.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defaultPoolSettings().apply(cfg)
	ctx := context.Background()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var lock, statement string
	if err := pool.QueryRow(ctx,
		`SELECT current_setting('lock_timeout'), current_setting('statement_timeout')`).Scan(&lock, &statement); err != nil {
		t.Fatalf("a pooled connection could not be opened with the pool's session defaults: %v", err)
	}
	if lock != "10s" || statement != "15s" {
		t.Fatalf("lock_timeout = %q, statement_timeout = %q; want 10s and 15s", lock, statement)
	}
}

// The job pool is smaller and opens nothing up front, and is otherwise the
// request pool: the same session bounds, whatever the environment set them to,
// the same workspace binding and the same tracing.
func TestTheJobPoolKeepsTheRequestPoolsSessionBounds(t *testing.T) {
	env := envOf(map[string]string{"DB_STATEMENT_TIMEOUT": "20s", "DB_IDLE_IN_TX_TIMEOUT": "45s"})
	requests, err := poolSettingsFromEnv(env)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := requests.forJobs(env)
	if err != nil {
		t.Fatal(err)
	}
	if jobs.maxConns != defaultJobPoolConns || jobs.minConns != 0 {
		t.Fatalf("job pool sized %d/%d, want %d/0", jobs.maxConns, jobs.minConns, defaultJobPoolConns)
	}
	if jobs.statementTimeout != requests.statementTimeout || jobs.idleInTxTimeout != requests.idleInTxTimeout {
		t.Fatalf("job pool timeouts %+v differ from the request pool's %+v", jobs, requests)
	}

	guard := &dbguard.Guard{}
	requestCfg, err := newPoolConfig("postgres://u:p@localhost:5432/db", requests, guard)
	if err != nil {
		t.Fatal(err)
	}
	jobCfg, err := newPoolConfig("postgres://u:p@localhost:5432/db", jobs, guard)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(jobCfg.ConnConfig.RuntimeParams, requestCfg.ConnConfig.RuntimeParams) {
		t.Fatalf("job pool session parameters %v, request pool %v",
			jobCfg.ConnConfig.RuntimeParams, requestCfg.ConnConfig.RuntimeParams)
	}
	for name, want := range map[string]string{
		"statement_timeout":                   "20000",
		"idle_in_transaction_session_timeout": "45000",
		"lock_timeout":                        "10000",
	} {
		if got := jobCfg.ConnConfig.RuntimeParams[name]; got != want {
			t.Errorf("job pool %s = %q, want %q", name, got, want)
		}
	}
	if jobCfg.PrepareConn == nil || jobCfg.ConnConfig.Tracer == nil {
		t.Error("the job pool has no workspace binding or no tracer")
	}
	if jobCfg.MaxConns != defaultJobPoolConns || requestCfg.MaxConns != requests.maxConns {
		t.Errorf("sizes %d and %d, want %d and %d", jobCfg.MaxConns, requestCfg.MaxConns,
			defaultJobPoolConns, requests.maxConns)
	}
}

func TestJobPoolSizeFromEnv(t *testing.T) {
	jobs, err := defaultPoolSettings().forJobs(envOf(map[string]string{"DB_JOB_MAX_CONNS": "12"}))
	if err != nil || jobs.maxConns != 12 {
		t.Fatalf("DB_JOB_MAX_CONNS=12 gave %+v, %v", jobs, err)
	}
	for _, raw := range []string{"0", "many", "201", "-3"} {
		if _, err := defaultPoolSettings().forJobs(envOf(map[string]string{"DB_JOB_MAX_CONNS": raw})); err == nil {
			t.Errorf("DB_JOB_MAX_CONNS=%q was accepted", raw)
		}
	}
}

// What a job does — pin a connection and hold a session-level advisory lock on
// it for the whole run (modulejobs.tick, the legacy password sweep,
// AutoUpdate) — leaves the request pool's connections to requests, even a
// request pool of one. Released through dbguard.ReleaseSessionLock, as the jobs
// do, the lock is free again for another session.
func TestAJobHoldingItsLockLeavesTheRequestPoolAlone(t *testing.T) {
	dsn := testutil.DSN(t)
	ctx := context.Background()
	requestSettings := defaultPoolSettings()
	requestSettings.maxConns, requestSettings.minConns = 1, 0
	jobSettings, err := requestSettings.forJobs(envOf(nil))
	if err != nil {
		t.Fatal(err)
	}
	guard := &dbguard.Guard{}
	open := func(s poolSettings) *pgxpool.Pool {
		t.Helper()
		cfg, err := newPoolConfig(dsn, s, guard)
		if err != nil {
			t.Fatal(err)
		}
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	requests, jobs := open(requestSettings), open(jobSettings)

	const key int64 = 0x6e786a6f62706f6c // "nxjobpol"
	conn, err := jobs.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, key).Scan(&locked); err != nil || !locked {
		t.Fatalf("take the lock: locked=%v, %v", locked, err)
	}

	if held := requests.Stat().AcquiredConns(); held != 0 {
		t.Fatalf("the request pool has %d connections out while only a job runs", held)
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var one int
	if err := requests.QueryRow(requestCtx, `SELECT 1`).Scan(&one); err != nil {
		t.Fatalf("a request could not get the request pool's only connection while a job held its lock: %v", err)
	}

	var lock, statement string
	if err := conn.QueryRow(ctx,
		`SELECT current_setting('lock_timeout'), current_setting('statement_timeout')`).Scan(&lock, &statement); err != nil {
		t.Fatal(err)
	}
	if lock != "10s" || statement != "15s" {
		t.Fatalf("the job's connection has lock_timeout = %q, statement_timeout = %q; want 10s and 15s", lock, statement)
	}

	if err := dbguard.ReleaseSessionLock(ctx, conn, key); err != nil {
		t.Fatal(err)
	}
	var free bool
	if err := requests.QueryRow(requestCtx,
		`SELECT pg_try_advisory_lock($1), pg_advisory_unlock($1)`, key).Scan(&free, new(bool)); err != nil || !free {
		t.Fatalf("after the release another session could not take the lock: free=%v, %v", free, err)
	}
}
