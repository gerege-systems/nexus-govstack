/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package appsdk

import (
	"context"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"
)

// InWorkspace runs fn in a transaction scoped to the caller, with the settings
// the platform's own row-level security reads (app.current_workspace,
// app.current_user), so an app's policies are written the same way.
func InWorkspace(ctx context.Context, db *pgxpool.Pool, c Caller, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`SELECT set_config('app.current_workspace', $1, true), set_config('app.current_user', $2, true)`,
			c.WorkspaceID, c.UserID); err != nil {
			return fmt.Errorf("appsdk: set the workspace: %w", err)
		}
		return fn(tx)
	})
}

// Migrate applies goose migrations under a session lock, so two copies of the
// app starting together during an update do not race. The history table is
// unqualified: it lands in the app's schema, which is its role's search_path.
func Migrate(ctx context.Context, db *pgxpool.Pool, migrations fs.FS) error {
	return MigrateIn(ctx, db, migrations, goose.DefaultTablename)
}

// MigrateIn is Migrate with a history table of its own, for a library that
// brings tables of its own into an app's schema (pkg/blocksdk).
func MigrateIn(ctx context.Context, db *pgxpool.Pool, migrations fs.FS, history string) error {
	sqlDB := stdlib.OpenDB(*db.Config().ConnConfig)
	defer func() { _ = sqlDB.Close() }()
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return fmt.Errorf("appsdk: prepare the migration lock: %w", err)
	}
	store, err := database.NewStore(goose.DialectPostgres, history)
	if err != nil {
		return fmt.Errorf("appsdk: migration history: %w", err)
	}
	provider, err := goose.NewProvider("", sqlDB, migrations, goose.WithStore(store), goose.WithSessionLocker(locker))
	if err != nil {
		return fmt.Errorf("appsdk: read migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("appsdk: migrate: %w", err)
	}
	return nil
}
