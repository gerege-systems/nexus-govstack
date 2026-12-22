/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Durable state for the shared signing usecase.
 */

package eidmongolia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// stateStore satisfies the cache interface the signing package
// (internal/platform/eid/sign) expects. That interface was written for Redis when
// it lived in a shared library, but the contract is only
// Set/Get of a string, and Postgres both satisfies it and survives a restart
// mid-ceremony — which matters, because losing the state loses the PDF the
// citizen has already approved on their phone.
//
// Every read and write is on the platform path (nexus.WithoutWorkspace), the
// way the housekeeping sweep below always was. registry.eid_sign_state has no
// column saying whose ceremony a row is — the key is the usecase's, and the
// ownership check is the usecase's (internal/platform/eid/sign) — so there is
// no row policy a request's role could be held to, and since 00209 the workspace
// role holds no privilege on the table at all: a request bound to an
// workspace or a person cannot reach another workspace's in-flight PDF
// by SQL, only through the usecase that checks the session.
type stateStore struct{ db *pgxpool.Pool }

// Set stores a value for ttl. The usecase hands over a struct, so anything
// that is not already a string is marshalled — matching what a JSON round-trip
// through Redis would have produced. ttl is the usecase's to choose
// (internal/platform/eid/sign): half an hour while a ceremony waits on a phone,
// longer once it holds a signature that has still to be stamped. The database's
// clock adds it, because Get and the sweep compare with the database's NOW().
func (s *stateStore) Set(ctx context.Context, key string, value any, ttl time.Duration) error {
	encoded, err := encodeState(value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(nexus.WithoutWorkspace(ctx),
		`INSERT INTO registry.eid_sign_state (key, value, expires_at)
		 VALUES ($1, $2, NOW() + $3::interval)
		 ON CONFLICT (key) DO UPDATE
		    SET value = EXCLUDED.value, updated_at = NOW(), expires_at = EXCLUDED.expires_at`,
		key, encoded, ttl.String())
	if err != nil {
		return fmt.Errorf("eidmongolia: storing signing state: %w", err)
	}
	return nil
}

// Get reads a value back. A missing key and an expired key are the same
// answer: the ceremony is gone.
func (s *stateStore) Get(ctx context.Context, key string) (string, error) {
	var value string
	err := s.db.QueryRow(nexus.WithoutWorkspace(ctx),
		`SELECT value FROM registry.eid_sign_state WHERE key = $1 AND expires_at > NOW()`, key).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("eidmongolia: signing state %q not found", key)
	}
	if err != nil {
		return "", fmt.Errorf("eidmongolia: reading signing state: %w", err)
	}
	return value, nil
}

func encodeState(value any) (string, error) {
	if s, ok := value.(string); ok {
		return s, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("eidmongolia: encoding signing state: %w", err)
	}
	return string(raw), nil
}

// sweepState deletes abandoned ceremonies.
func (s *Service) sweepState(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM registry.eid_sign_state WHERE expires_at < NOW()`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// StartHousekeeping removes abandoned ceremony state until ctx is cancelled.
func (s *Service) StartHousekeeping(ctx context.Context) {
	async.Every(ctx, "eid-state-housekeeping", 10*time.Minute, func(ctx context.Context) error {
		// Bounded so a slow database cannot pile sweeps on top of one
		// another once the interval comes round again.
		sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		removed, err := s.sweepState(sweepCtx)
		cancel()
		if err != nil {
			slog.Warn("eidmongolia: could not sweep abandoned signing state", "error", err)
			return err
		}
		if removed > 0 {
			slog.Info("eidmongolia: swept abandoned signing state", "count", removed)
		}
		return nil
	})
}
