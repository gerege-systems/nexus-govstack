/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// pendingTTL outlasts the longest a CA keeps a session alive.
const pendingTTL = 15 * time.Minute

// PendingStore keeps, per CA session, what this platform sent when it started
// it: the challenge, its name, the interactions string, the callback URL. A
// record is written at initiate and read at every poll until it ages out. It
// must be the platform's own — the signature is checked against it — and its
// one secret, the device-link sessionSecret, is sealed before it is written.
type PendingStore interface {
	// Put records a session for ttl; writing the same id again replaces the
	// record. A length rather than an instant, so that the store adds it to
	// the clock it later reads the record by — the database's, for the one
	// that keeps records there.
	Put(ctx context.Context, sessionID string, record []byte, ttl time.Duration) error
	// Get returns the record, or nil and no error when there is none or it has
	// expired.
	Get(ctx context.Context, sessionID string) ([]byte, error)
}

// WithPendingStore replaces the in-memory record of what was sent. nil keeps
// the default.
func WithPendingStore(s PendingStore) Option {
	return func(c *client) {
		if s != nil {
			c.store = s
		}
	}
}

// memoryPending is the default store: one process, lost on restart.
type memoryPending struct {
	mu      sync.Mutex
	records map[string]memoryRecord
}

type memoryRecord struct {
	data    []byte
	expires time.Time
}

func newMemoryPending() *memoryPending { return &memoryPending{records: map[string]memoryRecord{}} }

func (m *memoryPending) Put(_ context.Context, sessionID string, record []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for id, r := range m.records { // opportunistic sweep of sessions nobody polled to the end
		if now.After(r.expires) {
			delete(m.records, id)
		}
	}
	m.records[sessionID] = memoryRecord{data: record, expires: now.Add(ttl)}
	return nil
}

func (m *memoryPending) Get(_ context.Context, sessionID string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[sessionID]
	if !ok || time.Now().After(r.expires) {
		return nil, nil
	}
	return r.data, nil
}

// remember records what was sent for a session.
func (c *client) remember(ctx context.Context, sessionID string, rec *acspContext) error {
	rec.CreatedAt = time.Now()
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return c.store.Put(ctx, sessionID, data, pendingTTL)
}

// sent is what was recorded for a session, nil when nothing was. The record is
// NOT removed when the session ends: more than one page polls the same session
// — the sign-in tab keeps polling while the e-ID app hands the browser back to
// /auth/eid/callback, which polls too — and whichever asks second must still be
// able to verify the same answer. A record that was spent on the first COMPLETE
// left the second poll with "no record", a 502, and a citizen watching a
// spinner on the callback page while the other tab had already signed them in.
// Records leave by age (pendingTTL): the CA's own session outlives nothing that
// long, so nothing useful is ever lost. The only secret in a record is the
// device-link sessionSecret, sealed (SecretSealer) before it is stored.
func (c *client) sent(ctx context.Context, sessionID string) (*acspContext, error) {
	data, err := c.store.Get(ctx, sessionID)
	if err != nil || data == nil {
		return nil, err
	}
	var rec acspContext
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("decode the record: %w", err)
	}
	return &rec, nil
}
