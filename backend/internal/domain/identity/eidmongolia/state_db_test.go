/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The ceremony state against a real schema, and the mock rail that lives on it.
 * Skipped without TEST_DATABASE_URL; CI sets it.
 */

package eidmongolia

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

func statePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	return pool
}

// forget removes exactly the rows a test wrote, by key.
func forget(t *testing.T, pool *pgxpool.Pool, keys ...string) {
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM registry.eid_sign_state WHERE key = ANY($1)`, keys)
	})
}

func TestStateStoreRoundTripsAndOverwrites(t *testing.T) {
	pool := statePool(t)
	ctx := context.Background()
	store := &stateStore{db: pool}
	key := "eidmn-test:" + uuid.NewString()
	forget(t, pool, key)

	if err := store.Set(ctx, key, map[string]string{"step": "one"}, time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, key); err != nil || got != `{"step":"one"}` {
		t.Fatalf("got %q, %v", got, err)
	}
	// The usecase writes the same key at every step of a ceremony.
	if err := store.Set(ctx, key, "two", time.Minute); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, key); err != nil || got != "two" {
		t.Fatalf("after overwrite got %q, %v", got, err)
	}
}

func TestAnExpiredCeremonyIsGoneAndTheSweepRemovesIt(t *testing.T) {
	pool := statePool(t)
	ctx := context.Background()
	store := &stateStore{db: pool}
	key := "eidmn-test:" + uuid.NewString()
	forget(t, pool, key)

	if _, err := pool.Exec(ctx,
		`INSERT INTO registry.eid_sign_state (key, value, expires_at) VALUES ($1, 'stale', NOW() - INTERVAL '1 minute')`,
		key); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, key); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("an expired row read back as live: %v", err)
	}

	if _, err := (&Service{db: pool}).sweepState(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM registry.eid_sign_state WHERE key = $1`, key).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Error("the sweep left an expired ceremony behind")
	}
}

func TestTheMockCeremonyRunsThenCompletesThenDownloads(t *testing.T) {
	pool := statePool(t)
	ctx := context.Background()
	s := &Service{db: pool, mock: true}
	pdf := []byte("%PDF-1.7 demo")

	started, err := s.SignPDF(ctx, SignRequest{RegNo: "УБ1", FileName: "contract.pdf", PDF: pdf})
	if err != nil {
		t.Fatal(err)
	}
	key := mockPrefix + started.SessionID
	forget(t, pool, key)
	if len(started.VerificationCode) != 4 || started.DocumentHash == "" {
		t.Fatalf("started = %+v", started)
	}

	if state, err := s.PollSign(ctx, "УБ1", started.SessionID); err != nil || state != StateRunning {
		t.Fatalf("right after starting: %q, %v", state, err)
	}
	if _, err := s.DownloadSigned(ctx, "УБ1", started.SessionID); err == nil {
		t.Fatal("a running ceremony downloaded")
	}

	// Backdate the start rather than sleeping through mockApproval.
	raw, err := (&stateStore{db: pool}).Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	var state mockState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	state.StartedAt = time.Now().Add(-2 * mockApproval).Format(time.RFC3339Nano)
	if err := (&stateStore{db: pool}).Set(ctx, key, state, mockStateTTL); err != nil {
		t.Fatal(err)
	}

	if got, err := s.PollSign(ctx, "УБ1", started.SessionID); err != nil || got != StateCompleted {
		t.Fatalf("after approval: %q, %v", got, err)
	}
	signed, err := s.DownloadSigned(ctx, "УБ1", started.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if string(signed.PDF) != string(pdf) || signed.Filename != "contract-signed.pdf" {
		t.Fatalf("downloaded %q as %q", signed.PDF, signed.Filename)
	}
}
