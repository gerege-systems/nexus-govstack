/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PublicRole is the database role an unauthenticated route reads as through
// PublicRead. Migration 00151 creates it with no privileges at all; a module
// grants it SELECT on exactly what it publishes, usually a view:
//
//	GRANT USAGE ON SCHEMA myapp TO gerege_nexus_public;
//	GRANT SELECT ON myapp.public_certificates TO gerege_nexus_public;
const PublicRole = "gerege_nexus_public"

// PublicQuerier is what PublicRead lends: reads, and nothing to write with.
type PublicQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PublicRead runs fn in a read-only transaction as PublicRole.
//
// It is for the routes nobody signs in to — /verify/{ref}, a certificate
// check, a public register. Those carry no session, so dbguard runs them on
// the platform path, as the login role that reads every workspace's rows;
// a forgotten WHERE in such a handler publishes the whole table. Under
// PublicRole the same mistake reads only what a module has granted to the
// public, and a table nobody granted answers "permission denied".
//
// Writing is closed twice: the role holds no write privilege, and the
// transaction is READ ONLY from before its first query, after which
// PostgreSQL refuses to make it read-write. A grant given by mistake still
// cannot write. The app.* bindings are cleared for the transaction, so what
// a public view returns does not depend on who happens to be signed in.
//
// The role is a guard against mistakes, not against the module's own code: SQL
// that runs RESET ROLE inside fn is back on the login role (still read-only).
//
// db is the module's nexus.DB. The transaction is rolled back when fn returns;
// there is nothing in it to commit.
func PublicRead(ctx context.Context, db DB, fn func(q PublicQuerier) error) error {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// transaction_read_only as well as AccessMode, because a DB whose BeginTx
	// is a savepoint (a test's) ignores the options. One SELECT for all of it:
	// it takes the transaction's snapshot, which is what makes the read-only
	// mode irreversible from inside fn.
	if _, err := tx.Exec(ctx, `SELECT set_config('transaction_read_only', 'on', true), `+
		`set_config('role', $1, true), set_config('app.current_workspace', '', true), `+
		`set_config('app.allowed_workspaces', '', true), set_config('app.current_user', '', true)`, PublicRole); err != nil {
		return fmt.Errorf("nexus: cannot read as %s (migration 00151): %w", PublicRole, err)
	}
	return fn(tx)
}
