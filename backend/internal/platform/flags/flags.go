/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package flags answers "is this on for this workspace".
//
// The shape follows Unleash's guidance, and three of its recommendations are
// load-bearing here rather than decorative:
//
//   - **A flag has an owner and an expiry.** Not because the platform enforces
//     them, but because Snapshot names the ones that have lapsed. Flag debt
//     is branches of code nobody remembers deciding to keep, and the only cure
//     that works is somebody being reminded.
//   - **Rollout is by a stable hash.** A workspace that is inside a 20%
//     rollout stays inside it as the percentage grows, and does not flicker
//     between the two code paths from one request to the next.
//   - **A kill switch is a flag like any other.** The panic of switching a
//     module off should not need a deployment, and the mechanism for it should
//     be one everybody has already used for something calmer.
//
// Reads are from memory. Enabled is called inside request paths — the app gate
// asks it for every module request — so it is a map lookup behind a read lock,
// refreshed on a timer and dropped when a flag is written.
package flags

import (
	"context"
	"hash/fnv"
	"sync"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/reloader"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Kind is what a flag is for.
const (
	KindRelease    = "release"
	KindKillSwitch = "kill_switch"
	KindExperiment = "experiment"
)

// Flag is one flag and its rollout.
type Flag struct {
	Key         string     `json:"key"`
	Description string     `json:"description"`
	Owner       string     `json:"owner"`
	Kind        string     `json:"kind"`
	Enabled     bool       `json:"enabled"`
	Rollout     int        `json:"rollout"`
	ExpiresAt   *time.Time `json:"expires_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	// Overrides is the per-organisation answer, where one has been set.
	Overrides map[string]bool `json:"overrides,omitempty"`
}

// Expired reports whether a flag has outlived the date somebody gave it. The
// flag still works; what has expired is the excuse for it still existing.
func (f Flag) Expired(now time.Time) bool {
	return f.ExpiresAt != nil && now.After(*f.ExpiresAt)
}

// Store holds the flags in memory.
type Store struct {
	db *pgxpool.Pool

	mu    sync.RWMutex
	flags map[string]Flag
	// Reloader is the refresh-and-invalidate half (kernel/reloader), embedded
	// so its OnChange, Reload, StartRefresh, Changed and InvalidatePrefix are
	// this store's. Its invalidate tells the other replicas to reload; nil is
	// fine, the timer picks the change up within reloader.Interval.
	*reloader.Reloader
}

func NewStore(db *pgxpool.Pool) *Store {
	s := &Store{db: db, flags: map[string]Flag{}}
	s.Reloader = reloader.New("flags", "feature-flags-refresh", s.Load)
	return s
}

// Default is the process-wide store, for the same reason settings has one:
// Enabled is called from modules that should not have to be handed a store.
var Default *Store

// UseStore installs the process-wide store.
//
// Process-global: one store per process, last call wins. A test that installs
// one restores the previous value in t.Cleanup.
func UseStore(store *Store) { Default = store }

// Enabled answers for the workspace in ctx.
//
// A flag nobody has declared is **off**. That is the only safe default: a typo
// in a key would otherwise turn an unreleased feature on for everybody, and the
// failure would look like the feature working.
func Enabled(ctx context.Context, key string) bool {
	if Default == nil {
		return false
	}
	workspaceID, _ := nexus.WorkspaceID(ctx)
	return Default.enabled(key, workspaceID)
}

func (s *Store) enabled(key, workspaceID string) bool {
	s.mu.RLock()
	flag, known := s.flags[key]
	s.mu.RUnlock()
	if !known {
		return false
	}

	// A workspace's own answer wins over everything, including the
	// percentage: an override is somebody deciding about *them*, and a rollout
	// is a decision about a population.
	if enabled, overridden := flag.Overrides[workspaceID]; overridden {
		return enabled
	}
	if !flag.Enabled {
		return false
	}
	if flag.Rollout >= 100 {
		return true
	}
	if flag.Rollout <= 0 || workspaceID == "" {
		// No workspace to hash — a platform-path request — so a partial
		// rollout is off rather than a coin toss.
		return false
	}
	return bucket(flag.Key, workspaceID) < flag.Rollout
}

// bucket puts a workspace in 0…99 for one flag, the same way every time.
//
// The key is part of the hash so that two flags at 10% do not select the same
// tenth of workspaces — otherwise the same unlucky few would be the test
// subjects for everything.
func bucket(key, workspaceID string) int {
	digest := fnv.New32a()
	_, _ = digest.Write([]byte(key))
	_, _ = digest.Write([]byte{':'})
	_, _ = digest.Write([]byte(workspaceID))
	return int(digest.Sum32() % 100)
}

// Load reads every flag and its overrides.
func (s *Store) Load(ctx context.Context) error {
	rows, err := s.db.Query(ctx,
		`SELECT key, description, owner, kind, enabled, rollout, expires_at, updated_at
		   FROM registry.feature_flags`)
	if err != nil {
		return err
	}
	defer rows.Close()

	flags := map[string]Flag{}
	for rows.Next() {
		var flag Flag
		if err := rows.Scan(&flag.Key, &flag.Description, &flag.Owner, &flag.Kind,
			&flag.Enabled, &flag.Rollout, &flag.ExpiresAt, &flag.UpdatedAt); err != nil {
			return err
		}
		flag.Overrides = map[string]bool{}
		flags[flag.Key] = flag
	}
	if err := rows.Err(); err != nil {
		return err
	}

	overrides, err := s.db.Query(ctx,
		`SELECT flag_key, workspace_id::text, enabled FROM registry.feature_flag_overrides`)
	if err != nil {
		return err
	}
	defer overrides.Close()
	for overrides.Next() {
		var key, workspaceID string
		var enabled bool
		if err := overrides.Scan(&key, &workspaceID, &enabled); err != nil {
			return err
		}
		if flag, known := flags[key]; known {
			flag.Overrides[workspaceID] = enabled
		}
	}
	if err := overrides.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	s.flags = flags
	s.mu.Unlock()
	return nil
}

// List returns every flag.
func (s *Store) List(ctx context.Context) ([]Flag, error) {
	if err := s.Load(ctx); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	flags := make([]Flag, 0, len(s.flags))
	for _, flag := range s.flags {
		flags = append(flags, flag)
	}
	return flags, nil
}

// Snapshot is a summary for an administrator: how many flags there are
// and which of them have outlived their date.
func (s *Store) Snapshot(now time.Time) (total int, expired []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	expired = []string{}
	for key, flag := range s.flags {
		total++
		if flag.Expired(now) {
			expired = append(expired, key)
		}
	}
	return total, expired
}

// ModuleKillSwitch is the flag key that turns an app module off for everybody.
//
// A convention rather than a table: the app gate asks for
// "module.<app id>.disabled", so switching a module off is creating one flag
// with a name anybody can work out, and no code has to be changed to make a
// new module killable.
func ModuleKillSwitch(appID string) string { return "module." + appID + ".disabled" }

// JobKillSwitch is the same convention for one of a module's scheduled jobs
// (nexus.JobRunner): "job.<app id>.<name>.disabled" stops that job on every
// replica and leaves the module's routes and other jobs alone.
func JobKillSwitch(appID, name string) string { return "job." + appID + "." + name + ".disabled" }
