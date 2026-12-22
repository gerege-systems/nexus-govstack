/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package eid

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"time"

	"github.com/google/uuid"

	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// decoyTTL is how long a decoy session answers RUNNING before EXPIRED: as long
// as a real push stays RUNNING (measured at over nine minutes, normalizeStart),
// so the moment it expires does not say it was a decoy.
// ponytail: the CA documents no push lifetime; align this if it ever does.
const decoyTTL = 10 * time.Minute

// decoyLinger keeps a decoy's record past its end, so a late poll on any
// replica still reads EXPIRED rather than falling through to the CA.
const decoyLinger = 5 * time.Minute

// decoyKey is a decoy's record in the relying party's pending table, apart from
// every CA session id.
func decoyKey(sessionID string) string { return "decoy:" + sessionID }

// decoyRecord is what a decoy's row holds.
type decoyRecord struct {
	Until time.Time `json:"decoy_until"`
}

// KeepDecoysIn records decoys in the database beside the relying party's own
// session records, so a poll that lands on another replica, or after a
// restart, answers as this one would. Without it decoys live in this process.
func (s *EIDService) KeepDecoysIn(db nexus.DB) {
	if db != nil {
		s.decoyStore = pendingStore{db: db}
	}
}

// maxDecoys bounds the table. Past it a decoy is still handed out, just not
// remembered; the pushes that create decoys are budgeted per number and per
// address, so reaching it takes a flood that is already being refused.
const maxDecoys = 10000

// StartDecoy returns a session that looks like a started push and never
// completes.
//
// /auth/eid/start-id used to answer a number e-ID refused with its own 400,
// which made the endpoint an oracle for which national IDs are registered.
// The handler now answers that case with one of these: same status, same
// fields, the same flow binding, and a poll that behaves like a citizen who
// never picked up their phone. Nobody can approve it, because it exists only
// here.
func (s *EIDService) StartDecoy(ctx context.Context) *StartResult {
	id := newDecoyID()
	now := s.clock()
	if s.decoyStore != nil {
		record, _ := json.Marshal(decoyRecord{Until: now.Add(decoyTTL)})
		if err := s.decoyStore.Put(ctx, decoyKey(id), record, decoyTTL+decoyLinger); err != nil {
			// Still answered: this replica remembers it below.
			slog.Warn("could not record an e-ID decoy session", "error", err)
		}
	}
	s.mockMu.Lock()
	if s.decoys == nil {
		s.decoys = make(map[string]time.Time)
	}
	for decoy, until := range s.decoys {
		if now.After(until) {
			delete(s.decoys, decoy)
		}
	}
	if len(s.decoys) < maxDecoys {
		s.decoys[id] = now.Add(decoyTTL)
	}
	s.mockMu.Unlock()
	return &StartResult{SessionID: id, VerificationCode: newDecoyCode()}
}

// newDecoyID is a session id as unguessable as a real one.
func newDecoyID() string { return uuid.NewString() }

// newDecoyCode is a four-digit verification code, the shape e-ID returns.
func newDecoyCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "0000"
	}
	return fmt.Sprintf("%04d", n.Int64())
}

// pollDecoy answers for a decoy session, and reports whether sessionID is one.
// It holds the poll open the way the relying party does, so a decoy is not
// told apart by answering faster than a real session that nobody approved.
func (s *EIDService) pollDecoy(ctx context.Context, sessionID string) (*PollResult, bool) {
	s.mockMu.Lock()
	until, ok := s.decoys[sessionID]
	s.mockMu.Unlock()
	if !ok && s.decoyStore != nil {
		data, err := s.decoyStore.Get(ctx, decoyKey(sessionID))
		var record decoyRecord
		if ok = err == nil && data != nil && json.Unmarshal(data, &record) == nil; ok {
			until = record.Until
		}
	}
	if !ok {
		return nil, false
	}
	remaining := until.Sub(s.clock())
	if remaining <= 0 {
		s.mockMu.Lock()
		delete(s.decoys, sessionID)
		s.mockMu.Unlock()
		return &PollResult{State: coreeid.StateExpired}, true
	}
	timer := time.NewTimer(min(remaining, PollWindow))
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
	return &PollResult{State: coreeid.StateRunning}, true
}
