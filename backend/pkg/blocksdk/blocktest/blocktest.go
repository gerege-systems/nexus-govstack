/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package blocktest runs a building block for its tests, on a real database.
package blocktest

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
)

// Block is a block in a schema of its own, dropped when the test ends.
type Block struct {
	*blocksdk.Block
	t *testing.T
}

// New starts a block. It needs TEST_DATABASE_URL, and skips the test without
// it unless TEST_DATABASE_REQUIRED is set.
func New(t *testing.T, opts blocksdk.Options, setup func(*blocksdk.Block)) Block {
	t.Helper()
	address := testutil.OwnSchema(t)
	// With one connection a handler hangs that asks the pool while it is in a
	// transaction. With more it does so only when many come at once.
	if most := os.Getenv("TEST_POOL_MAX_CONNS"); most != "" {
		address += "&pool_max_conns=" + most
	}
	t.Setenv("DATABASE_URL", address)
	t.Setenv(blocksdk.EnvSecret, strings.Repeat("s", 32))
	t.Setenv(blocksdk.EnvClientID, "app_test")
	t.Setenv(blocksdk.EnvWorkspace, "00000000-0000-0000-0000-000000000001")
	t.Setenv("NEXUS_ISSUER", "https://nexus.example.mn")
	b, err := blocksdk.New(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	setup(b)
	return Block{b, t}
}

// Key makes a client with these permissions.
func (b Block) Key(permissions ...string) (blocksdk.Client, string) {
	b.t.Helper()
	c, key, err := b.AddKey(context.Background(), "test", "A system", permissions...)
	if err != nil {
		b.t.Fatal(err)
	}
	return c, key
}

// Do sends a request with a key and a JSON body, and fails the test unless it
// is answered with status.
func (b Block) Do(status int, method, path, key, body string) *httptest.ResponseRecorder {
	b.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	rec := httptest.NewRecorder()
	b.Router.ServeHTTP(rec, req)
	if rec.Code != status {
		b.t.Fatalf("%s %s answered %d %s, want %d", method, path, rec.Code, rec.Body, status)
	}
	return rec
}
