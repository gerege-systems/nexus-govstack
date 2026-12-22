/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * nexus.Organisations on the caller's own role: listed workspaces are readable
 * to any role because of the workspaces_are_read_across policy, so the lookup
 * needs no workspace or person binding and works from either.
 */

package me

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// listedWorkspace is the one definition of "listed": a team workspace that is
// answering. Over registry.workspaces aliased t.
const listedWorkspace = `t.type = 'team' AND t.suspended_at IS NULL AND t.deletion_scheduled_at IS NULL`

// AsWorkspaces is the adapter the plane provides.
func AsWorkspaces(s *Store) nexus.Workspaces { return orgLookup{s} }

type orgLookup struct{ s *Store }

func (o orgLookup) one(ctx context.Context, col, val string) (nexus.Workspace, error) {
	var r nexus.Workspace
	err := o.s.db.QueryRow(ctx, `SELECT t.id::text, t.slug, t.name FROM registry.workspaces t
		 WHERE `+listedWorkspace+` AND `+col+` = $1`, val).Scan(&r.ID, &r.Slug, &r.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, nexus.ErrListedWorkspaceNotFound
	}
	if err != nil {
		return r, fmt.Errorf("look up a workspace: %w", err)
	}
	return r, nil
}

func (o orgLookup) Find(ctx context.Context, slug string) (nexus.Workspace, error) {
	return o.one(ctx, "t.slug", slug)
}

// ByID checks the id first so a malformed one is "not found", not a cast error.
func (o orgLookup) ByID(ctx context.Context, id string) (nexus.Workspace, error) {
	if _, err := uuid.Parse(id); err != nil {
		return nexus.Workspace{}, nexus.ErrListedWorkspaceNotFound
	}
	return o.one(ctx, "t.id", id)
}

func (o orgLookup) Search(ctx context.Context, q string, limit int) ([]nexus.Workspace, error) {
	if limit < 1 || limit > 50 {
		limit = 50
	}
	rows, err := o.s.db.Query(ctx, `SELECT t.id::text, t.slug, t.name FROM registry.workspaces t
		 WHERE `+listedWorkspace+`
		   AND ($1 = '' OR t.name ILIKE '%' || $1 || '%' OR t.slug ILIKE '%' || $1 || '%')
		 ORDER BY t.name LIMIT $2`, strings.TrimSpace(q), limit)
	if err != nil {
		return nil, fmt.Errorf("search workspaces: %w", err)
	}
	defer rows.Close()
	found := make([]nexus.Workspace, 0, 16)
	for rows.Next() {
		var r nexus.Workspace
		if err := rows.Scan(&r.ID, &r.Slug, &r.Name); err != nil {
			return nil, fmt.Errorf("read a workspace: %w", err)
		}
		found = append(found, r)
	}
	return found, rows.Err()
}
