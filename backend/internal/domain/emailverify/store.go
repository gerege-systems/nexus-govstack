/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Persistence for the email verification service.
 */

package emailverify

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type store struct {
	db *pgxpool.Pool
}

const verificationColumns = `
	id::text, workspace_id::text, source, purpose, email, status,
	expires_at, verified_at, created_at`

func scanVerification(row pgx.Row) (*Verification, error) {
	var v Verification
	if err := row.Scan(&v.ID, &v.WorkspaceID, &v.Source, &v.Purpose, &v.Email,
		&v.Status, &v.ExpiresAt, &v.VerifiedAt, &v.CreatedAt); err != nil {
		return nil, err
	}
	return &v, nil
}

type newVerification struct {
	WorkspaceID string
	Source      string
	Purpose     string
	Email       string
	RefHash     string
	RequestedIP string
	// Lifetime is how long the code is good for. The database's clock adds
	// it: takeAttempt and the sweep compare expires_at with the database's
	// NOW().
	Lifetime time.Duration
}

func (s *store) insertVerification(ctx context.Context, in newVerification) (*Verification, error) {
	row := s.db.QueryRow(ctx, `
		INSERT INTO workspace.email_verifications
			(workspace_id, source, purpose, email, token_hash, redirect_url,
			 requested_ip, expires_at)
		VALUES ($1, $2, $3, $4, $5, '', $6, NOW() + $7::interval)
		RETURNING `+verificationColumns,
		in.WorkspaceID, in.Source, in.Purpose, in.Email, in.RefHash,
		in.RequestedIP, in.Lifetime.String())
	return scanVerification(row)
}

func (s *store) deleteVerification(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM workspace.email_verifications WHERE id = $1`, id)
	return err
}

// recordSent keeps what /check needs and the service's deadline.
func (s *store) recordSent(ctx context.Context, id, requestID string, expiresAt time.Time) (*Verification, error) {
	row := s.db.QueryRow(ctx, `
		UPDATE workspace.email_verifications SET provider_request_id = $2, expires_at = $3 WHERE id = $1
		RETURNING `+verificationColumns, id, requestID, expiresAt)
	return scanVerification(row)
}

// takeAttempt spends one try at a live verification and returns its request
// id. One conditional UPDATE, so the cap holds against concurrent guesses.
func (s *store) takeAttempt(ctx context.Context, id string, max int) (string, error) {
	var requestID string
	err := s.db.QueryRow(ctx, `
		UPDATE workspace.email_verifications SET attempts = attempts + 1
		WHERE id = $1::uuid AND status = 'PENDING' AND expires_at > NOW()
		  AND attempts < $2 AND provider_request_id IS NOT NULL
		RETURNING provider_request_id`, id, max).Scan(&requestID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrCodeSpent
	}
	return requestID, err
}

// workspaceOf is the workspace a verification was sent for.
func (s *store) workspaceOf(ctx context.Context, id string) (string, error) {
	var workspaceID string
	err := s.db.QueryRow(ctx, `SELECT workspace_id::text FROM workspace.email_verifications WHERE id = $1::uuid`, id).Scan(&workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrCodeSpent
	}
	return workspaceID, err
}

// markVerified records an approved code.
func (s *store) markVerified(ctx context.Context, id string) (*Verification, error) {
	row := s.db.QueryRow(ctx, `
		UPDATE workspace.email_verifications
		SET status = 'VERIFIED', verified_at = NOW()
		WHERE id = $1::uuid AND status = 'PENDING'
		RETURNING `+verificationColumns, id)
	verification, err := scanVerification(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCodeSpent
	}
	return verification, err
}

// countWorkspaceSends returns how many links a workspace asked for inside the window
// and when the oldest of them was, which is what a Retry-After is computed from.
func (s *store) countWorkspaceSends(ctx context.Context, workspaceID string, since time.Time) (int, *time.Time, error) {
	var count int
	var oldest *time.Time
	err := s.db.QueryRow(ctx, `
		SELECT COUNT(*), MIN(created_at)
		FROM workspace.email_verifications
		WHERE workspace_id = $1 AND created_at >= $2`, workspaceID, since).Scan(&count, &oldest)
	return count, oldest, err
}

func (s *store) lastSendTo(ctx context.Context, workspaceID, email string) (*time.Time, error) {
	var last *time.Time
	err := s.db.QueryRow(ctx, `
		SELECT MAX(created_at)
		FROM workspace.email_verifications
		WHERE workspace_id = $1 AND email = $2`, workspaceID, email).Scan(&last)
	return last, err
}

func (s *store) expirePending(ctx context.Context) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE workspace.email_verifications
		SET status = 'EXPIRED'
		WHERE status = 'PENDING' AND expires_at <= NOW()`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *store) purgeOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		DELETE FROM workspace.email_verifications WHERE created_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
