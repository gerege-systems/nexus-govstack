/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package testutil

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// OwnSchema is a database address for one test of a program that brings its own
// tables, a building block for example: an empty schema, and a role that owns
// it and is nothing else, as in production. Both are dropped when the test ends.
func OwnSchema(t testing.TB) string {
	t.Helper()
	dsn := DSN(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		Skip(t, "the test database does not answer: "+err.Error())
	}
	name := "own_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := conn.Exec(ctx, "CREATE ROLE "+name+"; CREATE SCHEMA "+name+" AUTHORIZATION "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(ctx, "DROP SCHEMA "+name+" CASCADE; DROP ROLE "+name); err != nil {
			t.Errorf("the test's schema is left behind: %v", err)
		}
		_ = conn.Close(ctx)
	})
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	return dsn + separator + "search_path=" + name + "&role=" + name // each connection starts with SET ROLE
}
