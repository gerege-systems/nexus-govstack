/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package waysin is the one rule about removing a way into an account: never
// the last one. The person's own unlink (internal/domain/identity) uses it,
// and so must any other path that removes an identity, so the guard lives on
// the floor every plane shares.
package waysin

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrUnknownKind is a kind other than "eid" or "sso".
	ErrUnknownKind = errors.New("unknown identity kind")
	// ErrLast is the account's only remaining identity.
	ErrLast = errors.New("the last way of signing in cannot be removed")
	// ErrNoSuch is an identity the account does not have.
	ErrNoSuch = errors.New("no such linked identity")
)

// Unlink counts and deletes inside the caller's transaction, one person at a
// time. kind is "eid" (subject is the person_etsi) or "sso" (issuer and
// subject).
//
// Counting outside a transaction was a race: two unlinks sent together — two
// tabs, or a double click — each counted two identities and each removed one,
// and the account was left with no way in. The lock is an advisory one keyed
// on the person rather than FOR UPDATE on their user row: it serialises
// exactly these two statements and needs no write privilege on registry.users
// from the role the request runs as.
func Unlink(ctx context.Context, tx pgx.Tx, userID, kind, issuer, subject string) error {
	var remove string
	var args []any
	switch kind {
	case "eid":
		remove = `DELETE FROM registry.user_eid_identities WHERE user_id = $1 AND user_etsi = $2`
		args = []any{userID, subject}
	case "sso":
		remove = `DELETE FROM registry.user_sso_identities WHERE user_id = $1 AND issuer = $2 AND subject = $3`
		args = []any{userID, issuer, subject}
	default:
		return ErrUnknownKind
	}

	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('identity.unlink:' || $1::text, 0))`, userID); err != nil {
		return fmt.Errorf("unlink identity: lock: %w", err)
	}
	var linked int
	if err := tx.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM registry.user_sso_identities WHERE user_id = $1::uuid)
		      + (SELECT count(*) FROM registry.user_eid_identities WHERE user_id = $1::uuid)`,
		userID).Scan(&linked); err != nil {
		return fmt.Errorf("unlink identity: count: %w", err)
	}
	if linked <= 1 {
		return ErrLast
	}
	tag, err := tx.Exec(ctx, remove, args...)
	if err != nil {
		return fmt.Errorf("unlink identity: delete: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoSuch
	}
	return nil
}
