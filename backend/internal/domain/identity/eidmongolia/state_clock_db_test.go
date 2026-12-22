/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package eidmongolia

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Ceremony state expires on the database's clock, the one Get and the sweep
// compare it with. created_at (on the first write) and updated_at (on an
// overwrite) are the statement's own NOW(), so an expiry from the same clock is
// that instant plus the ttl to the microsecond; one computed in this process
// never is.
func TestCeremonyStateExpiresOnTheDatabasesClock(t *testing.T) {
	pool := statePool(t)
	ctx := context.Background()
	store := &stateStore{db: pool}
	key := "eidmn-test:" + uuid.NewString()
	forget(t, pool, key)
	const ttl = 30 * time.Minute

	if err := store.Set(ctx, key, "one", ttl); err != nil {
		t.Fatal(err)
	}
	var exact bool
	if err := pool.QueryRow(ctx,
		`SELECT expires_at = created_at + $2::interval FROM registry.eid_sign_state WHERE key = $1`,
		key, ttl.String()).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("the expiry is not the row's own created_at plus the ttl: it came from another clock")
	}

	if err := store.Set(ctx, key, "two", ttl); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT expires_at = updated_at + $2::interval FROM registry.eid_sign_state WHERE key = $1`,
		key, ttl.String()).Scan(&exact); err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Error("an overwrite's expiry is not its own updated_at plus the ttl: it came from another clock")
	}
}
