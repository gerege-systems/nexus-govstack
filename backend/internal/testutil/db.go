/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package testutil is what tests share: the one test database.
//
// A test that needs PostgreSQL reads TEST_DATABASE_URL through DSN or DB and
// skips without it, so `go test ./...` runs anywhere. CI sets
// TEST_DATABASE_REQUIRED=1, and then a missing or unreachable database fails
// the test instead: a database test that skips in CI is a test that was never
// run.
package testutil

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DSN is TEST_DATABASE_URL, a migrated test database.
func DSN(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		stop(t, "set TEST_DATABASE_URL to a migrated test database")
	}
	return dsn
}

// DB is a pool on DSN, pinged, and closed when the test ends.
func DB(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), DSN(t))
	if err != nil {
		stop(t, "connect to TEST_DATABASE_URL: "+err.Error())
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(context.Background()); err != nil {
		stop(t, "TEST_DATABASE_URL is unreachable: "+err.Error())
	}
	return pool
}

// Skip skips a database test whose database is not in the state it needs
// (no workspace policies, no platform role), or fails it when
// TEST_DATABASE_REQUIRED=1: in CI that state is a broken migration, not an
// absent database.
func Skip(t testing.TB, msg string) {
	t.Helper()
	stop(t, msg)
}

func stop(t testing.TB, msg string) {
	t.Helper()
	if os.Getenv("TEST_DATABASE_REQUIRED") == "1" {
		t.Fatal(msg)
	}
	t.Skip(msg)
}
