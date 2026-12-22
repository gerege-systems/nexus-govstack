/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexustest"
)

// A module publishes one view to the public role and keeps its table. Through
// PublicRead the view answers, the table refuses, and nothing writes — not
// even a table somebody granted INSERT on by mistake.
func TestPublicReadSeesOnlyWhatWasGrantedAndWritesNothing(t *testing.T) {
	pool := nexustest.Open(t)
	ctx := context.Background()

	// Committed, because PublicRead on the pool runs on a connection of its
	// own; dropped at the end.
	const schema = `
	CREATE SCHEMA nexus_public_test;
	CREATE TABLE nexus_public_test.certificates (ref text PRIMARY KEY, holder text NOT NULL, secret text NOT NULL);
	INSERT INTO nexus_public_test.certificates VALUES ('C-1', 'Бат', 'do not publish');
	CREATE VIEW nexus_public_test.public_certificates AS SELECT ref, holder FROM nexus_public_test.certificates;
	CREATE TABLE nexus_public_test.misgranted (id int);
	GRANT USAGE ON SCHEMA nexus_public_test TO gerege_nexus_public;
	GRANT SELECT ON nexus_public_test.public_certificates TO gerege_nexus_public;
	GRANT SELECT, INSERT ON nexus_public_test.misgranted TO gerege_nexus_public;`
	drop := func() { _, _ = pool.Exec(ctx, `DROP SCHEMA IF EXISTS nexus_public_test CASCADE`) }
	drop()
	t.Cleanup(drop)
	if _, err := pool.Exec(ctx, schema); err != nil {
		t.Fatal(err)
	}

	sqlstate := func(err error) string {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return pgErr.Code
		}
		return ""
	}

	for name, db := range map[string]nexus.DB{
		"pool":           pool,
		"test savepoint": nexustest.DB(nexustest.Tx(t, pool)),
	} {
		t.Run(name, func(t *testing.T) {
			var holder, role string
			err := nexus.PublicRead(ctx, db, func(q nexus.PublicQuerier) error {
				return q.QueryRow(ctx, `SELECT holder, current_user FROM nexus_public_test.public_certificates
				                        WHERE ref = 'C-1'`).Scan(&holder, &role)
			})
			if err != nil || holder != "Бат" || role != nexus.PublicRole {
				t.Fatalf("the granted view: %q as %q, %v", holder, role, err)
			}

			err = nexus.PublicRead(ctx, db, func(q nexus.PublicQuerier) error {
				var secret string
				return q.QueryRow(ctx, `SELECT secret FROM nexus_public_test.certificates`).Scan(&secret)
			})
			if sqlstate(err) != "42501" {
				t.Fatalf("the ungranted table: %v, want permission denied (42501)", err)
			}
			err = nexus.PublicRead(ctx, db, func(q nexus.PublicQuerier) error {
				var n int
				return q.QueryRow(ctx, `SELECT count(*) FROM registry.users`).Scan(&n)
			})
			if sqlstate(err) != "42501" {
				t.Fatalf("a core table: %v, want permission denied (42501)", err)
			}

			// INSERT is granted here by mistake; the transaction still refuses.
			err = nexus.PublicRead(ctx, db, func(q nexus.PublicQuerier) error {
				rows, err := q.Query(ctx, `INSERT INTO nexus_public_test.misgranted VALUES (1) RETURNING id`)
				if err != nil {
					return err
				}
				rows.Close()
				return rows.Err()
			})
			if sqlstate(err) != "25006" {
				t.Fatalf("an insert: %v, want read_only_sql_transaction (25006)", err)
			}
			// …and cannot be talked out of it from inside.
			err = nexus.PublicRead(ctx, db, func(q nexus.PublicQuerier) error {
				for _, sql := range []string{`SET TRANSACTION READ WRITE`,
					`INSERT INTO nexus_public_test.misgranted VALUES (2) RETURNING id`} {
					rows, err := q.Query(ctx, sql)
					if err != nil {
						return err
					}
					rows.Close()
					if err := rows.Err(); err != nil {
						return err
					}
				}
				return nil
			})
			if code := sqlstate(err); code != "25001" && code != "25006" {
				t.Fatalf("SET TRANSACTION READ WRITE, then an insert: %v, want it refused", err)
			}
		})
	}

	// The role itself: no login, reachable from the API role, and holding
	// nothing in the core's schemas.
	var login, member bool
	var tables int
	if err := pool.QueryRow(ctx, `
		SELECT r.rolcanlogin,
		       pg_has_role('gerege_nexus_api', r.oid, 'MEMBER'),
		       (SELECT count(*) FROM pg_tables t
		         WHERE t.schemaname IN ('registry', 'workspace', 'platform', 'public')
		           AND has_table_privilege(r.oid, format('%I.%I', t.schemaname, t.tablename), 'SELECT,INSERT,UPDATE,DELETE'))
		  FROM pg_roles r WHERE r.rolname = $1`, nexus.PublicRole).Scan(&login, &member, &tables); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			t.Fatal("gerege_nexus_public does not exist; apply migration 00151")
		}
		t.Fatal(err)
	}
	if login || !member || tables != 0 {
		t.Fatalf("gerege_nexus_public: login=%v, api member=%v, core tables it can touch=%d", login, member, tables)
	}
}
