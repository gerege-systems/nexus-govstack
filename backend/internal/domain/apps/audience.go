/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Who may use an app.
//
// An administrator keeps an app to some workspaces and people
// (registry.app_audience, migration 00174). An app with no row is open to
// everyone; a row closes it to every workspace and every person it does not
// list. For a workspace it is part of allowedSQL and allowance, beside the
// workspace's own allowed list; for a person, userAudienceSQL and
// closedToUser. Installations and data are left alone either way.

// ErrAppClosedToUser is an install or enable of an app an administrator keeps from
// this person.
var ErrAppClosedToUser = errors.New("this app is not open to you")

// errClosedToUserMessage is what the person store answers with 403.
const errClosedToUserMessage = "this app is not open to you; the platform operator decides who may use it"

// orgAudienceSQL is true when the app in appColumn is open to the workspace in
// workspaceColumn. Both are column references or placeholders written in this
// package, never input.
func orgAudienceSQL(workspaceColumn, appColumn string) string {
	return `NOT EXISTS (SELECT 1 FROM registry.app_audience aud
	                     WHERE aud.app_id = ` + appColumn + `
	                       AND NOT ((` + workspaceColumn + `)::uuid = ANY(aud.workspace_ids)))`
}

// userAudienceSQL is the same for the person in userColumn.
func userAudienceSQL(userColumn, appColumn string) string {
	return `NOT EXISTS (SELECT 1 FROM registry.app_audience aud
	                     WHERE aud.app_id = ` + appColumn + `
	                       AND NOT ((` + userColumn + `)::uuid = ANY(aud.user_ids)))`
}

// closedTo is the apps an administrator keeps from one workspace (column
// tenant_ids) or one person (user_ids).
func (ai *AppInstaller) closedTo(ctx context.Context, column, id string) (map[string]bool, error) {
	rows, err := ai.db.Query(ctx,
		`SELECT app_id FROM registry.app_audience WHERE NOT ($1::uuid = ANY(`+column+`))`, id)
	if err != nil {
		return nil, fmt.Errorf("read the apps closed to %s: %w", column, err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	closed := make(map[string]bool, len(ids))
	for _, appID := range ids {
		closed[appID] = true
	}
	return closed, nil
}

// closedToUser is the apps an administrator keeps from this person.
func (ai *AppInstaller) closedToUser(ctx context.Context, userID string) (map[string]bool, error) {
	if userID == "" {
		return nil, nil
	}
	return ai.closedTo(ctx, "user_ids", userID)
}

// requireOpenToUser refuses an app an administrator keeps from this person.
func (ai *AppInstaller) requireOpenToUser(ctx context.Context, userID, appID string) error {
	closed, err := ai.closedToUser(ctx, userID)
	if err != nil {
		return err
	}
	if closed[appID] {
		return fmt.Errorf("%w: %s", ErrAppClosedToUser, appID)
	}
	return nil
}
