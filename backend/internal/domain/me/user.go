/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * A person's own workspace, and the requests they made to other people's.
 *
 * Not a plane in the database. The first design for this was one — its own
 * role, its own GUC, its own policy on the supplier's tables — because the
 * question looked like "how does a citizen read across a hundred
 * workspaces". Migration 00085 changed the question by giving every person a
 * workspace of their own, and a citizen acting inside one is an ordinary member
 * of an ordinary workspace: app.current_workspace is set, tenant_isolation
 * applies, gerege_nexus_workspace is the role. There is nothing to read across.
 *
 * It is still its own package, and workspace_layers_test.go holds it to that
 * in both directions: it imports no other workspace feature, and none imports
 * it. A workspace query is written for somebody acting inside a workspace,
 * and importing one here is how it comes to run for somebody who is in none.
 * What this package needs from a session is one question — who is this token —
 * and a question is a port, which internal/server passes in.
 *
 * The whole of the read side is the one statement below.
 */

package me

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Store answers for one person's home.
type Store struct {
	db *pgxpool.Pool
	// forgetGrants drops a workspace's cached grants everywhere once a
	// membership here has changed (leaving a team); nil until wired.
	forgetGrants func(workspaceID string)
}

// UseGrantInvalidation wires what a left team's cached grants are dropped by,
// as access's own membership writes and an accepted invitation do.
func (s *Store) UseGrantInvalidation(forget func(workspaceID string)) { s.forgetGrants = forget }

// New builds it. It performs no I/O.
func New(db *pgxpool.Pool) *Store { return &Store{db: db} }

// Item is one row as a screen wants it. Separate from nexus.UserItem, which
// is what a module hands in: this one carries what the platform added — when it
// arrived, when it last moved, and the name of the workspace holding it.
type Item struct {
	ID        string `json:"id"`
	SourceApp string `json:"source_app"`
	SourceRef string `json:"source_ref"`
	Provider  string `json:"provider"`
	Code      string `json:"code"`
	Status    string `json:"status"`
	Answer    string `json:"answer"`
	// Screen is the app's page for this request, where the citizen reads it (nexus.UserItem.Screen).
	Screen    string `json:"screen,omitempty"`
	OpenedAt  string `json:"opened_at"`
	UpdatedAt string `json:"updated_at"`
}

// Items is everything published to the person this request is being made by.
//
// No user_id in the WHERE clause, and that is not an oversight: the row-level
// policy on registry.person_items is what limits this to the caller's own rows,
// and writing the condition again here would mean two answers to the same
// question — one of which somebody could edit.
//
// The policy compares against app.current_user, which dbguard binds from the
// session's claims. Until 00093 it compared against the workspace, which worked
// only because each person had one of their own; keyed by the person, these
// rows follow them into a workspace and out the other side.
//
// Named columns rather than a star, the way every statement in this repository
// is written: a column added to the table later should not arrive on a screen
// because a SELECT was lazy.
func (s *Store) Items(ctx context.Context, limit int) ([]Item, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(ctx, `
		SELECT i.id::text, i.source_app, i.source_ref,
		       COALESCE(t.name, ''), i.code, i.status, i.answer, i.screen,
		       i.opened_at, i.updated_at
		  FROM registry.user_items i
		  LEFT JOIN registry.workspaces t ON t.id = i.provider_workspace_id
		 ORDER BY i.updated_at DESC, i.id
		 LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list this person's requests: %w", err)
	}
	defer rows.Close()

	items := make([]Item, 0, 16)
	for rows.Next() {
		var item Item
		var opened, updated time.Time
		if err := rows.Scan(&item.ID, &item.SourceApp, &item.SourceRef,
			&item.Provider, &item.Code, &item.Status, &item.Answer, &item.Screen,
			&opened, &updated); err != nil {
			return nil, fmt.Errorf("read a request: %w", err)
		}
		// RFC 3339 rather than the driver's own rendering: this is a wire
		// format, and a screen that parses two shapes on two deployments is a
		// bug waiting for a timezone.
		item.OpenedAt = opened.Format(time.RFC3339)
		item.UpdatedAt = updated.Format(time.RFC3339)
		items = append(items, item)
	}
	return items, rows.Err()
}

// Publish is nexus.UserFeed: a module telling a citizen where their request
// has got to.
//
// The Gerege number is the module's natural word for a person — it is what the
// applicant record on the other side carries — and the home is found by the
// account that owns it, so this resolves one into the other and hands the
// account on. One statement, and it is here rather than inside the function
// because ge_id is nullable: an account opened with a password has none, and a
// function keyed on it could never reach them. The core's own publisher
// (join.go) skips this step entirely, having had the account all along.
func (s *Store) Publish(ctx context.Context, geID int64, item nexus.UserItem) error {
	var userID string
	err := s.db.QueryRow(ctx,
		`SELECT id::text FROM registry.users WHERE ge_id = $1`, geID).Scan(&userID)
	if err != nil {
		return fmt.Errorf("find the person carrying Gerege number %d: %w", geID, err)
	}
	return s.PublishTo(ctx, userID, item)
}

// PublishTo is the write itself, for a caller that already knows the account.
//
// Everything that makes it safe is in the database. registry.publish_person_item
// is SECURITY DEFINER — it has to be, because the row goes into a workspace the
// caller is not bound to and the policy would refuse it — so the function is
// deliberately narrow: it finds the home by its owner, refuses anything that is
// not a personal workspace, writes one table's named columns, and holds EXECUTE
// for one role. Migrations 00086 and 00089 set those rules out and the tests
// beside this file hold them.
//
// This wrapper adds nothing to them, which is the point. It takes the caller's
// context, so the write joins the caller's own transaction and its own audit
// row rather than opening a second one that can commit without them.
func (s *Store) PublishTo(ctx context.Context, accountID string, item nexus.UserItem) error {
	var provider any
	if item.ProviderWorkspaceID != "" {
		provider = item.ProviderWorkspaceID
	}
	if _, err := s.db.Exec(ctx,
		// Every parameter cast, because the function is resolved by its argument
		// types and pgx sends them untyped: without the casts PostgreSQL cannot
		// choose the overload and refuses the call before it runs.
		`SELECT registry.publish_user_item($1::uuid, $2::uuid, $3::text, $4::text, $5::text, $6::text, $7::text, $8::text, $9::text)`,
		accountID, provider, item.SourceApp, item.SourceRef, item.Code, item.Status, item.Answer, item.Screen, item.Decide); err != nil {
		return fmt.Errorf("publish a request into %s's home: %w", accountID, err)
	}
	return nil
}

// AsUserFeed is the adapter the plane provides, kept beside the thing it
// adapts the way every other rail in this tree is.
func AsUserFeed(s *Store) nexus.UserFeed { return s }
