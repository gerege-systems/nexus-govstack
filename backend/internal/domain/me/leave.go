/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A founder deletes the workspace they opened, and a person their own
// account: both thirty days out, both undoable until then. The rules live in
// the SQL functions of migration 00157; this file names their refusals.

var (
	// ErrNotFounder: the workspace is not one this person founded and still
	// administers — or, for a restore, not one they themselves scheduled.
	ErrNotFounder = errors.New("only the person who founded this workspace may do that")
	// ErrAlreadyScheduled: the workspace is already on its way out.
	ErrAlreadyScheduled = errors.New("this workspace is already scheduled for deletion")
)

// SoleAdminError refuses an account deletion that would leave workspaces
// with nobody to run them.
type SoleAdminError struct{ Workspaces string }

func (e *SoleAdminError) Error() string {
	return "you are the root or the only admin of " + e.Workspaces + "; delete it or name another admin first"
}

// FoundedWorkspace is one workspace this person opened.
type FoundedWorkspace struct {
	ID                  string     `json:"id"`
	Name                string     `json:"name"`
	Slug                string     `json:"slug"`
	DeletionScheduledAt *time.Time `json:"deletion_scheduled_at"`
	Restorable          bool       `json:"restorable"`
}

// FoundedWorkspaces lists them, with their deletion state.
func (s *Store) FoundedWorkspaces(ctx context.Context, userID string) ([]FoundedWorkspace, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id::text, name, slug, deletion_scheduled_at, restorable
		   FROM registry.founded_workspaces($1::uuid)`, userID)
	if err != nil {
		return nil, fmt.Errorf("founded workspaces: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[FoundedWorkspace])
}

// DeleteWorkspace schedules a founded workspace's deletion.
func (s *Store) DeleteWorkspace(ctx context.Context, userID, workspaceID string) (time.Time, error) {
	var due time.Time
	err := s.db.QueryRow(ctx,
		`SELECT registry.schedule_workspace_deletion($1::uuid, $2::uuid)`, userID, workspaceID).Scan(&due)
	return due, leaveRefusal(err)
}

// RestoreWorkspace takes back a deletion the founder scheduled.
func (s *Store) RestoreWorkspace(ctx context.Context, userID, workspaceID string) error {
	_, err := s.db.Exec(ctx,
		`SELECT registry.cancel_workspace_deletion($1::uuid, $2::uuid)`, userID, workspaceID)
	return leaveRefusal(err)
}

// DeleteAccount schedules this person's own account for deletion and ends
// every session they hold; signing in again within thirty days cancels it.
func (s *Store) DeleteAccount(ctx context.Context, userID string) (time.Time, error) {
	var due time.Time
	err := s.db.QueryRow(ctx, `SELECT registry.schedule_account_deletion($1::uuid)`, userID).Scan(&due)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55000" {
		return due, &SoleAdminError{Workspaces: pgErr.Hint}
	}
	return due, leaveRefusal(err)
}

// The refusals of leaving a team (registry.leave_workspace).
var (
	// ErrNotTeamMember: no active membership of a team by that id.
	ErrNotTeamMember = errors.New("you are not a member of that team")
	// ErrOwnerStays: the owner, who created the team, does not leave it.
	ErrOwnerStays = errors.New("the owner cannot leave the team; delete it instead")
	// ErrLastAdmin: the team would be left with nobody to run it.
	ErrLastAdmin = errors.New("the team must keep an admin")
)

// LeaveWorkspace ends this person's membership of a team, as a member leaves
// a Claude or ChatGPT team: their roles go, and their sessions there end.
func (s *Store) LeaveWorkspace(ctx context.Context, userID, workspaceID string) error {
	_, err := s.db.Exec(ctx, `SELECT registry.leave_workspace($1::uuid, $2::uuid)`, userID, workspaceID)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		if s.forgetGrants != nil {
			s.forgetGrants(workspaceID)
		}
		return nil
	case errors.As(err, &pgErr) && (pgErr.Code == "P0002" || pgErr.Code == "22P02"): // none, or not a uuid
		return ErrNotTeamMember
	case errors.As(err, &pgErr) && pgErr.Code == "23001":
		return ErrOwnerStays
	case errors.As(err, &pgErr) && pgErr.Code == "55000":
		return ErrLastAdmin
	}
	return fmt.Errorf("leave the team: %w", err)
}

func leaveRefusal(err error) error {
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &pgErr) && pgErr.Code == "42501":
		return ErrNotFounder
	case errors.As(err, &pgErr) && pgErr.Code == "55000":
		return ErrAlreadyScheduled
	case errors.As(err, &pgErr) && pgErr.Code == "22P02": // not a uuid
		return ErrNotFounder
	}
	return err
}
