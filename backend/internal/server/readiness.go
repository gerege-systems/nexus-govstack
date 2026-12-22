/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// What /ready means beyond "the database answers a ping".
//
// A blue/green rollout starts the new release beside the old one and moves
// traffic when the new one says it is ready. Two things can make that answer a
// lie while the database is perfectly reachable:
//
//   - The schema is behind the binary. The deploy runs migrations before it
//     starts the new slot, but a migration that failed and was rolled back, or
//     a slot started by hand, leaves a binary expecting tables that are not
//     there. Behind is refused; ahead is not — the release being replaced runs
//     on the new schema for the length of the drain, and it must stay ready
//     (migrations are forward-compatible for one release, docs/OPERATIONS.md).
//
//   - Tenant isolation is not on. dbguard switches on after a probe, and a
//     process that started while the database was down serves with the
//     row-level binding off until the retry succeeds. Serving workspace data in
//     that window is the thing the guard exists to prevent, so the process
//     answers 503 instead: not ready, and nothing but the infrastructure routes.

// isolationGuard is the part of dbguard.Guard readiness needs. Probed rather
// than Enabled: a database without the policies and roles is a state dbguard
// documents as normal and leaves running, and waiting for Enabled there would
// keep every route at 503 for the life of the process.
type isolationGuard interface{ Probed() bool }

// rowQuerier is the part of the pool the schema check needs.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type readiness struct {
	guard  isolationGuard
	schema *schemaGate
}

// isolationPending reports whether requests must be refused because no probe
// has yet decided whether the row-level binding applies. Without a guard (tests
// that build a server directly) nothing is pending.
func (rd *readiness) isolationPending() bool {
	return rd != nil && rd.guard != nil && !rd.guard.Probed()
}

// infrastructurePath is what stays reachable while isolation is pending: the
// probes that say so, and the metrics that let somebody see it.
func infrastructurePath(path string) bool {
	return path == "/health" || path == "/ready" || path == "/metrics"
}

// failClosed refuses every request but the infrastructure routes while workspace
// isolation is off. It is the minimal safe answer: a handler cannot run a
// workspace-scoped query unguarded if it is never reached.
func (rd *readiness) failClosed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rd.isolationPending() && !infrastructurePath(r.URL.Path) {
			httpx.JSON(w, http.StatusServiceUnavailable, map[string]string{
				"status": "error", "message": "the platform is starting; try again shortly",
			})
			return
		}
		next.ServeHTTP(w, r)
	})
}

var errSchemaBehind = errors.New("the database schema is behind this release")

// schemaGate compares the newest migration this release ships with the newest
// one the database has applied.
type schemaGate struct {
	binary  int64 // 0: unknown, the check is off
	ok      atomic.Bool
	logOnce sync.Once
}

// newSchemaGate reads the migrations the image carries. A release that cannot
// find them (a distribution laying out its image differently, a test) runs
// without the check and says so once, rather than never becoming ready.
func newSchemaGate(dir string) *schemaGate {
	version, err := latestMigrationVersion(os.DirFS(dir))
	if err != nil {
		slog.Warn("schema version check is off: could not read this release's migrations",
			"dir", dir, "error", err)
		return &schemaGate{}
	}
	return &schemaGate{binary: version}
}

// latestMigrationVersion is the highest goose version among NNNNN_name.sql.
func latestMigrationVersion(fsys fs.FS) (int64, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return 0, fmt.Errorf("list migrations: %w", err)
	}
	var latest int64
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		prefix, _, found := strings.Cut(name, "_")
		if !found {
			continue
		}
		version, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil || version < 1 {
			continue
		}
		latest = max(latest, version)
	}
	if latest == 0 {
		return 0, errors.New("no migration files found")
	}
	return latest, nil
}

// schemaBehind is the whole rule: behind refuses, equal or ahead does not.
func schemaBehind(binary, database int64) bool {
	return database < binary
}

const schemaVersionQuery = `SELECT COALESCE(MAX(version_id), 0) FROM public.goose_db_version WHERE is_applied`

// ready returns nil when the schema is at or ahead of this release. Once it has
// been, the answer is kept: the schema does not move backwards under a running
// release in any procedure this deployment follows.
func (g *schemaGate) ready(ctx context.Context, db rowQuerier) error {
	if g == nil || g.binary == 0 || g.ok.Load() {
		return nil
	}
	var database int64
	if err := db.QueryRow(ctx, schemaVersionQuery).Scan(&database); err != nil {
		// The login role may not be the owner (API_DATABASE_URL) and need not
		// be able to read goose's bookkeeping. That is a privilege the API has
		// no other use for, so the check turns itself off rather than holding
		// /ready at 503 for ever; the deploy still runs migrations before it
		// starts the slot.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42501" {
			slog.Warn("schema version check is off: the database role cannot read public.goose_db_version",
				"remedy", "GRANT SELECT ON public.goose_db_version TO the API login role")
			g.ok.Store(true)
			return nil
		}
		g.logOnce.Do(func() {
			slog.Error("could not read the schema version; /ready answers 503", "error", err)
		})
		return fmt.Errorf("read the schema version: %w", err)
	}
	if schemaBehind(g.binary, database) {
		g.logOnce.Do(func() {
			slog.Error("the database schema is behind this release; /ready answers 503 until the migrations run",
				"database_version", database, "release_version", g.binary)
		})
		return errSchemaBehind
	}
	g.ok.Store(true)
	return nil
}
