/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// The state of an eID signing ceremony holds the PDF being signed, in base64.
// 00103 capped it at 8192 characters and every real document failed to start;
// 00135 lets a 10 MiB document through (~14.1M characters with its JSON) and
// still refuses what no ceremony can produce. One transaction, rolled back.
func TestAnEIDSignStateHoldsATenMebibyteDocument(t *testing.T) {
	pool := hygienePool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const insert = `INSERT INTO registry.eid_sign_state (key, value, expires_at) VALUES ($1, $2, $3)`
	expires := time.Now().Add(time.Minute)

	fits := strings.Repeat("A", 14_200_000)
	if _, err := tx.Exec(ctx, insert, "test:eid-sign-state-fits", fits, expires); err != nil {
		t.Fatalf("a 10 MiB document's state was refused: %v", err)
	}

	if _, err := tx.Exec(ctx, "SAVEPOINT too_big"); err != nil {
		t.Fatal(err)
	}
	tooBig := strings.Repeat("A", 16<<20+1)
	_, err = tx.Exec(ctx, insert, "test:eid-sign-state-too-big", tooBig, expires)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "eid_sign_state_value_size" {
		t.Fatalf("a state past 16 MiB answered %v, want check_violation on eid_sign_state_value_size", err)
	}
}
