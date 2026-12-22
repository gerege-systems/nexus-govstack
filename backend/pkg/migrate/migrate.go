/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The database migration runner, as a package.
 *
 * It lives here rather than only in cmd/migrate for the reason pkg/host does:
 * a distribution carries modules of its own with schemas of their own, and the
 * only process that runs as the database owner is this one. The API's startup
 * pass applies the same schemas, but on a deployment whose API logs in as
 * gerege_nexus_api (00115) it cannot run DDL — a distribution module's new
 * migration failed there with "permission denied", only logged, and the one
 * way to land it was to boot the API as the superuser once. A distribution's
 * own cmd/migrate is now:
 *
 *	func main() {
 *	    migrate.Main(migrate.Options{
 *	        Modules: map[string]fs.FS{developer.ID: developer.Migrations()},
 *	    })
 *	}
 *
 * The platform's own cmd/migrate is the same call with no Modules.
 */

package migrate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
)

// Options is what a caller varies.
type Options struct {
	// Modules is the schema of the caller's own modules, by the app id each
	// registers under (nexus.Register / nexus.Migrations). They are applied
	// after the platform's own and the core's modules, each under
	// public.goose_db_version_<last segment of the id> — the table the API's
	// startup pass reads, so what ran here is not run again there. An id the
	// core already carries is refused rather than applied twice.
	Modules map[string]fs.FS

	// Dir is where the platform migrations are, "db/migrations" when empty.
	// Main sets it from MIGRATIONS_DIR.
	Dir string

	// Table is the history of those migrations, "public.goose_db_version" when
	// empty; an unqualified name is put in public. Main sets it from
	// MIGRATIONS_TABLE.
	Table string
}

// errUsage marks a command the deploy's own contract rejects; Main exits 2 on
// it, as cmd/migrate always has.
var errUsage = errors.New("invalid migration command")

// errLockHeld is a run that found another one still going when its wait ended.
var errLockHeld = errors.New("another migration run holds the migration lock")

// migrationLockTimeout bounds how long one migration statement queues for a
// lock, the bound the API's own module pass has (appinstall): a DDL queued
// behind a long transaction for ACCESS EXCLUSIVE holds every later reader and
// writer of that table behind it for as long as it waits. After 10s the
// statement fails with a lock_timeout error, its migration rolls back, and the
// deploy stops with the table as it was.
const migrationLockTimeout = "10s"

// How long a run waits for another to finish: five minutes, goose's own default
// and what the module pass waits, probed every second rather than every five so
// that test suites calling Run side by side (pkg/nexustest) do not idle. A run
// that finds nothing to apply holds the lock for milliseconds. Variables so a
// test need not wait.
var lockProbeSeconds, lockProbeAttempts uint64 = 1, 300

// Main is a whole migrate command: DATABASE_URL, MIGRATIONS_DIR,
// MIGRATIONS_TABLE and the command line are read, Run is called and the
// process exits non-zero on failure.
func Main(opts Options) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://postgres:postgrespassword@localhost:5432/platform_db?sslmode=disable"
	}

	command, args := "up", []string(nil)
	if len(os.Args) > 1 {
		command, args = os.Args[1], os.Args[2:]
	}

	// Where the migrations are, and which table records what has run.
	//
	// Both are configurable for one reason: a distribution repository — a
	// product built on this platform with its own tables — has to migrate its
	// own schema, and it cannot do that through this binary while the directory
	// is a constant. The version table matters just as much: goose keeps one
	// row per applied version in one table, so a distribution's 00001 and the
	// platform's 00001 would be the same row. Each history needs its own table.
	//
	//	MIGRATIONS_DIR=db/appstore MIGRATIONS_TABLE=goose_db_version_appstore migrate up
	opts.Dir = os.Getenv("MIGRATIONS_DIR")
	opts.Table = os.Getenv("MIGRATIONS_TABLE")

	if err := Run(context.Background(), dbURL, opts, command, args...); err != nil {
		slog.Error("migration failed", "error", err)
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

// Run applies command to the database at dbURL: the platform's migrations in
// opts.Dir under opts.Table, and — for `up` on the platform's own history —
// the schema of every module the core carries and of opts.Modules, as the
// owner this runs as. The runtime roles' writes on every migration history are
// revoked afterwards, whether or not the modules succeeded.
func Run(ctx context.Context, dbURL string, opts Options, command string, args ...string) error {
	if err := validateArgs(command, args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}

	modules, err := moduleSchemas(opts.Modules)
	if err != nil {
		return err
	}

	migrationsDir := opts.Dir
	if migrationsDir == "" {
		migrationsDir = "db/migrations"
	}
	// Histories are deployment bookkeeping, not workspace data, so an unqualified
	// name is anchored in public. Migration 00080 removes public from the
	// application's search_path; leaving goose to search would either hide the
	// platform history or create a second history in workspace.
	table := strings.TrimSpace(opts.Table)
	if table == "" {
		table = "public.goose_db_version"
	} else if !strings.Contains(table, ".") {
		table = "public." + table
	}

	db, err := openForMigration(dbURL)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set the goose dialect: %w", err)
	}
	goose.SetTableName(table)

	// `version` prints the bare number and nothing else, because the deploy
	// reads it: the version recorded before `up` is where `down-to` returns the
	// database when a migration in the rollout fails.
	if command == "version" {
		version, err := goose.GetDBVersionContext(ctx, db)
		if err != nil {
			return fmt.Errorf("read the schema version: %w", err)
		}
		fmt.Println(version)
		return nil
	}

	fmt.Printf("Running goose migration command %q on %s...\n", command, migrationsDir)
	// One run at a time. Two started together — two replicas of a compose
	// stack, a deploy beside a hand-run command — would both read the same
	// version and both apply the next file; the loser fails on what the winner
	// has just created. The lock is released before the modules, whose own
	// passes take the same one.
	if err := withMigrationLock(ctx, db, func() error {
		return goose.RunContext(ctx, command, db, migrationsDir, args...)
	}); err != nil {
		return err
	}
	fmt.Println("Migrations executed successfully!")

	// The modules, after the schema they build on. Only for the platform's own
	// history going up — decided by the history table, not by MIGRATIONS_DIR,
	// which a distribution may point at the core's own directory. A
	// distribution's own history is its own, and a rollback of the platform
	// leaves module schemas alone, the way removing an app does.
	if command == "up" && table == "public.goose_db_version" {
		if err := migrateModules(ctx, db, modules); err != nil {
			// The revoke still runs: a version table this run created must
			// not be left writable by the API until the next deploy.
			if rerr := revokeVersionTableWrites(ctx, db); rerr != nil {
				slog.Error("could not revoke the runtime roles' writes on the migration history", "error", rerr)
			}
			return fmt.Errorf("module migration: %w", err)
		}
	}

	return revokeVersionTableWrites(ctx, db)
}

// openForMigration is a database/sql handle on dbURL whose every session gives
// up on a lock after migrationLockTimeout. The platform's own migrations and
// the modules' run on it alike: both alter tables live traffic is writing.
func openForMigration(dbURL string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(dbURL)
	if err != nil {
		return nil, fmt.Errorf("parse the database URL: %w", err)
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["lock_timeout"] = migrationLockTimeout
	return stdlib.OpenDB(*cfg), nil
}

// withMigrationLock runs fn while one session of db holds goose's advisory
// lock — the lock every module pass takes (here and in appinstall), so a
// platform migration and a module's are never applied at the same moment
// either. A run that finds the lock taken probes for it and, when the wait
// ends, fails with errLockHeld rather than queueing for as long as the other
// run lasts.
//
// The lock is the session's, not the transaction's: goose's global API runs
// each migration on whichever connection the handle gives it, and this one
// connection is held aside for nothing but the lock.
func withMigrationLock(ctx context.Context, db *sql.DB, fn func() error) error {
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(lockProbeSeconds, lockProbeAttempts))
	if err != nil {
		return fmt.Errorf("prepare the migration lock: %w", err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open a connection for the migration lock: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if err := locker.SessionLock(ctx, conn); err != nil {
		return fmt.Errorf("%w (waited %d s; this run applied nothing): %w", errLockHeld, lockProbeSeconds*lockProbeAttempts, err)
	}
	defer func() {
		// Without the caller's cancellation: a run that was interrupted still
		// has to let the next one in.
		if err := locker.SessionUnlock(context.WithoutCancel(ctx), conn); err != nil {
			// The lock ends with its session, so the connection is discarded
			// rather than returned to the handle still holding it.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			slog.Warn("could not release the migration lock; its connection was closed instead", "error", err)
		}
	}()
	return fn()
}

// moduleSchemas is the caller's modules, by app id. The core carries none of
// its own.
func moduleSchemas(extra map[string]fs.FS) (map[string]fs.FS, error) {
	modules := map[string]fs.FS{}
	for id, fsys := range extra {
		if fsys == nil {
			return nil, fmt.Errorf("module %s has no migrations", id)
		}
		modules[id] = fsys
	}
	return modules, nil
}

// migrateModules applies the schema of every module in modules, each under
// its own history, as the owner this command runs as.
//
// The API applies the same schemas at startup, and on a deployment whose API
// logs in as gerege_nexus_api (00115) that attempt cannot run DDL: without
// this, a module's tables would never be created there. Run here first, the
// API's pass finds its history complete and runs nothing.
//
// db is openForMigration's: a bounded lock wait, as the API's own pass has
// (appinstall). A module's table is written by live traffic, and an ALTER
// queued behind a long transaction would otherwise hold every writer behind it
// for as long as that transaction lasts.
func migrateModules(ctx context.Context, db *sql.DB, modules map[string]fs.FS) error {
	ids := make([]string, 0, len(modules))
	for id := range modules {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		table, err := apps.VersionTable(id)
		if err != nil {
			return err
		}
		locker, err := lock.NewPostgresSessionLocker()
		if err != nil {
			return fmt.Errorf("prepare the migration lock for %s: %w", id, err)
		}
		provider, err := goose.NewProvider(goose.DialectPostgres, db, modules[id],
			goose.WithTableName(table), goose.WithSessionLocker(locker))
		if err != nil {
			return fmt.Errorf("prepare migrations for %s: %w", id, err)
		}
		results, err := provider.Up(ctx)
		if err != nil {
			return fmt.Errorf("migrate %s: %w", id, err)
		}
		fmt.Printf("module %s: %d migration(s) applied\n", id, len(results))
	}
	return nil
}

// revokeVersionTableWrites takes DML on every goose version table away from
// every role the API runs as, after every run.
//
// 00115 revokes it once, but its ALTER DEFAULT PRIVILEGES grants DML on every
// table this owner creates later — including the goose_db_version_<slug> a
// distribution's first run creates. A history the API can rewrite is a history
// an injection can make the next deploy re-run. Repeating the revoke here, as
// the owner, covers every table that exists when a deploy finishes.
//
// Every runtime role, not only the login role: the login role is NOINHERIT, so
// what it may do after dbguard's SET ROLE is what gerege_nexus_workspace (most
// requests) or gerege_nexus_operator (the removed operator plane's) may do — and until 00209 the
// workspace role held DML on public.goose_db_version and, through 00169's default
// privileges on public, on every module history created after it.
func revokeVersionTableWrites(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `
		DO $revoke$
		DECLARE
		    v RECORD;
		    runtime TEXT;
		BEGIN
		    SELECT string_agg(quote_ident(rolname), ', ' ORDER BY rolname) INTO runtime
		      FROM pg_roles
		     WHERE rolname IN ('gerege_nexus_api', 'gerege_nexus_workspace', 'gerege_nexus_operator',
		                       'gerege_nexus_public', 'gerege_nexus_dwh_reader');
		    IF runtime IS NULL THEN
		        RETURN;
		    END IF;
		    FOR v IN
		        SELECT schemaname, tablename FROM pg_tables WHERE tablename LIKE 'goose\_db\_version%'
		    LOOP
		        EXECUTE format('REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON %I.%I FROM %s',
		                       v.schemaname, v.tablename, runtime);
		    END LOOP;
		END
		$revoke$`)
	if err != nil {
		return fmt.Errorf("revoke the runtime roles' writes on the migration history: %w", err)
	}
	return nil
}

// validateArgs checks the two commands the deploy depends on before a
// connection is opened. Everything else is handed to goose as it always was.
func validateArgs(command string, args []string) error {
	switch command {
	case "version":
		if len(args) != 0 {
			return errors.New("version takes no arguments")
		}
	case "down-to":
		if len(args) != 1 {
			return errors.New("down-to takes exactly one version")
		}
		if v, err := strconv.ParseInt(args[0], 10, 64); err != nil || v < 0 {
			return fmt.Errorf("down-to: %q is not a schema version", args[0])
		}
	}
	return nil
}
