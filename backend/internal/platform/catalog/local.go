/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// The local App Store.
//
// The catalogue the registry serves is global: every app of every deployment.
// What this deployment's stores offer is the part of it an operator added
// (registry.local_apps, migration 00171), plus what ships with the deployment:
// an app compiled into this binary needs no row, because it is already here.
// The workspace and user stores both read the list, so it lives on the floor
// beneath them.

// Querier is the one method LocalApps needs: a pool, or a transaction.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LocalApps is registry.local_apps: the set of app ids. The caller's context
// decides the role it is read as.
func LocalApps(ctx context.Context, db Querier) (map[string]bool, error) {
	rows, err := db.Query(ctx, `SELECT app_id FROM registry.local_apps`)
	if err != nil {
		return nil, fmt.Errorf("read the local App Store: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read the local App Store: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the local App Store: %w", err)
	}
	return out, nil
}
