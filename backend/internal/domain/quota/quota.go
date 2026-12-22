/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package quota answers "may this workspace have any more".
//
// It is small on purpose. The limits are set by a deployment administrator,
// the numbers are counted nightly by the metering job (CP-5), and this is the
// third piece: the check itself, in one place that every enforcement point
// calls rather than each of them reading the two tables their own way.
//
// Every limit's soft/hard rule is here (decide): the member count (Users,
// checked inside the joining transaction), AI calls (AICalls, behind
// auth's QuotaRail) and storage (Storage, the file store's uploads).
package quota

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/usage"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrExceeded is a hard limit refusing.
//
// Soft limits do not produce it: they log and allow, which is the difference
// between measuring a boundary and enforcing one, and every workspace
// crosses the first before anybody decides on the second.
var ErrExceeded = errors.New("this workspace has reached its limit")

// Limit is one workspace's ceiling and where it stands against it.
type Limit struct {
	Max       int
	Used      int64
	Hard      bool
	Unlimited bool
}

// Exceeded reports whether one more would cross the line.
func (l Limit) Exceeded(adding int64) bool {
	return !l.Unlimited && l.Used+adding > int64(l.Max)
}

// Storage decides whether a workspace may keep another `adding` bytes.
//
// The number it checks against is the last measurement rather than a live sum,
// because summing every blob on the platform on every upload would make the
// check cost more than the upload. A workspace can therefore cross its
// storage limit by whatever it uploads between two nightly measurements, and
// that is the right trade: a storage quota is a commercial boundary, not a
// safety one — the disk alert is what protects the platform.
func Storage(ctx context.Context, db nexus.DB, workspaceID string, adding int64) error {
	limit, err := storageLimit(ctx, db, workspaceID)
	if err != nil {
		// A check that cannot run allows. Refusing every upload because a
		// quota query failed would turn a slow database into an outage for
		// workspaces nowhere near their limit.
		slog.Warn("quota: could not check the storage limit", "workspace_id", workspaceID, "error", err)
		return nil
	}
	// Bytes in, megabytes stored: the limit is written in megabytes because
	// that is what an operator types, and rounding up means a 1 MB limit
	// admits one file of 1 MB rather than one of 1 048 577 bytes.
	addingMB := (adding + 1048575) / 1048576
	if err := decide(limit, addingMB, "storage_mb", workspaceID); err != nil {
		return fmt.Errorf("%w: %d MB of %d MB", err, limit.Used, limit.Max)
	}
	return nil
}

// storageLimit reads the ceiling and the latest measurement in one statement.
func storageLimit(ctx context.Context, db nexus.DB, workspaceID string) (Limit, error) {
	var maximum int
	var enforcement string
	var used int64
	err := db.QueryRow(ctx,
		`SELECT COALESCE(q.max_storage_mb, -1), COALESCE(q.enforcement, 'soft'),
		        COALESCE((SELECT value FROM registry.usage_events u
		                   WHERE u.workspace_id = q.workspace_id AND u.metric = 'storage_mb'
		                   ORDER BY u.day DESC LIMIT 1), 0)
		   FROM registry.workspace_quotas q
		  WHERE q.workspace_id = $1::uuid`, workspaceID).Scan(&maximum, &enforcement, &used)
	if errors.Is(err, pgx.ErrNoRows) {
		// No row is the ordinary case: a workspace nobody has set a limit
		// for has none.
		return Limit{Unlimited: true}, nil
	}
	if err != nil {
		return Limit{}, err
	}
	if maximum < 0 {
		return Limit{Unlimited: true}, nil
	}
	return Limit{Max: maximum, Used: used, Hard: enforcement == "hard"}, nil
}

// Users decides whether one more person may join workspaceID, inside the
// transaction that adds them.
//
// The workspace's joins are serialised for the rest of tx, so two people
// arriving together cannot both read the count before either is written: the
// second waits for the first to commit and then counts it. Being inside tx,
// a failed read cannot fall open the way Storage does — the transaction is
// already aborted — so it is returned.
func Users(ctx context.Context, tx pgx.Tx, workspaceID string) error {
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('quota:users:' || $1::text, 0))`, workspaceID); err != nil {
		return fmt.Errorf("quota: take the workspace's join lock: %w", err)
	}
	var maximum int
	var enforcement string
	var current int64
	err := tx.QueryRow(ctx,
		`SELECT COALESCE(q.max_users, -1), COALESCE(q.enforcement, 'soft'),
		        (SELECT count(*) FROM workspace.members m WHERE m.workspace_id = $1::uuid)
		   FROM registry.workspaces t
		   LEFT JOIN registry.workspace_quotas q ON q.workspace_id = t.id
		  WHERE t.id = $1::uuid`, workspaceID).Scan(&maximum, &enforcement, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("quota: read the user limit: %w", err)
	}
	if maximum < 0 {
		return nil
	}
	return decide(Limit{Max: maximum, Used: current, Hard: enforcement == "hard"}, 1, "users", workspaceID)
}

// AICalls decides whether a workspace may make one more AI call this
// month, against the last usage collection. The Limit is returned either way
// so the refusal can say where the workspace stands.
func AICalls(ctx context.Context, db *pgxpool.Pool, workspaceID string) (Limit, error) {
	var maximum int
	var enforcement string
	err := db.QueryRow(ctx,
		`SELECT COALESCE(max_ai_calls_monthly, -1), enforcement
		   FROM registry.workspace_quotas WHERE workspace_id = $1::uuid`, workspaceID).Scan(&maximum, &enforcement)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && maximum < 0) {
		return Limit{Unlimited: true}, nil
	}
	if err != nil {
		return Limit{}, err
	}
	used, err := usage.MonthToDate(ctx, db, workspaceID, usage.AICalls)
	if err != nil {
		return Limit{}, err
	}
	limit := Limit{Max: maximum, Used: used, Hard: enforcement == "hard"}
	return limit, decide(limit, 1, "ai_calls", workspaceID)
}

// decide is the soft/hard rule every limit shares: soft logs and allows,
// hard refuses.
func decide(limit Limit, adding int64, metric, workspaceID string) error {
	if !limit.Exceeded(adding) {
		return nil
	}
	if !limit.Hard {
		slog.Warn("quota: a workspace is over its limit",
			"workspace_id", workspaceID, "metric", metric, "limit", limit.Max, "used", limit.Used)
		return nil
	}
	return ErrExceeded
}
