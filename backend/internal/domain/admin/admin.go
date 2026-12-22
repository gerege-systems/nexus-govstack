/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package admin is who administers the deployment, from inside the shell
// (/admin): people whose registry.users.is_admin is set.
//
// The flag is the deployment's, not a workspace's. A workspace's own
// administrators are a role on its membership (auth.HoldsAdminSQL); the two
// are separate questions and are kept separate here.
//
// The first administrator is made from the server's shell (cmd/bootstrap), not
// from a web page: reaching a fresh deployment first must not be enough to own
// it, and being able to run a command beside the database is the strongest
// proof of being its operator that the platform can ask for.
//
// The workspace role may read is_admin and never write it (migration 00209), so
// every write here runs on the platform path, after whatever authorisation the
// caller has made.
package admin

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/dbguard"
)

var (
	// ErrNoSuchUser is an address that names no active account.
	ErrNoSuchUser = errors.New("no active account has that e-mail address")
	// ErrLastAdmin refuses to leave the deployment with nobody to administer it.
	ErrLastAdmin = errors.New("the last administrator cannot be removed")
)

// lockKey serialises every change to who administers the deployment, so two
// demotions at once cannot each see the other as the remaining administrator.
const lockKey = 0x6e78_6164_6d6e // "nxadmn"

// Exists reports whether the deployment has an active administrator.
func Exists(ctx context.Context, db *pgxpool.Pool) (bool, error) {
	var found bool
	err := db.QueryRow(dbguard.OnPlatformPath(ctx),
		`SELECT EXISTS (SELECT 1 FROM registry.users WHERE is_admin AND active)`).Scan(&found)
	return found, err
}

// Promote makes the active account with this address an administrator. It is
// idempotent: promoting an administrator again changes nothing and succeeds.
func Promote(ctx context.Context, db *pgxpool.Pool, email string) (string, error) {
	return set(ctx, db, byEmail, email, true, nil)
}

// Demote takes the flag away, unless it would leave no administrator.
func Demote(ctx context.Context, db *pgxpool.Pool, email string) (string, error) {
	return set(ctx, db, byEmail, email, false, nil)
}

// The two ways an account is named: the command line knows an address, the
// API an id. Constants, so the WHERE clause is never built from input.
const (
	byEmail = `lower(email) = lower($1)`
	byID    = `id::text = $1`
)

// record writes the act's audit row inside the change's own transaction, so
// that neither commits without the other. Nil for the command line, whose
// record is the shell it was run from.
type record func(ctx context.Context, tx pgx.Tx, id string) error

func set(ctx context.Context, db *pgxpool.Pool, match, key string, admin bool, audit record) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", ErrNoSuchUser
	}
	ctx = dbguard.OnPlatformPath(ctx)
	var id string
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(lockKey)); err != nil {
			return err
		}
		err := tx.QueryRow(ctx,
			`UPDATE registry.users SET is_admin = $2
			  WHERE `+match+` AND active
			  RETURNING id::text`, key, admin).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoSuchUser
		}
		if err != nil {
			return err
		}
		if !admin {
			var left bool
			if err := tx.QueryRow(ctx,
				`SELECT EXISTS (SELECT 1 FROM registry.users WHERE is_admin AND active)`).Scan(&left); err != nil {
				return err
			}
			if !left {
				return ErrLastAdmin
			}
		}
		if audit != nil {
			return audit(ctx, tx, id)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return id, nil
}
