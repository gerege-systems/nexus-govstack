/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

// Tables whose foreign key is deliberately left without an index, and why.
//
// Both are the probes a migration writes to prove itself: a handful of rows
// that exist so a test can ask whether the isolation is on. An index on a
// table with five rows costs more to keep than the scan it saves.
var foreignKeysWithoutAnIndex = map[string]string{
	"dbguard_probe(workspace_id)":   "a probe of five rows",
	"reporting_probe(workspace_id)": "a probe of five rows",
}

// Columns that are deliberately `text`, and why.
//
// It is the place a reviewer writes the reason when a column genuinely cannot
// carry its length in its type, so that "no length" is a decision rather than
// an omission.
var columnsThatAreDeliberatelyText = map[string]string{
	// The PDF being signed, base64, for the life of an eID ceremony: up to
	// 10 MiB of document is ~14.1M characters, past varchar's 10,485,760
	// ceiling. Bounded instead by CHECK eid_sign_state_value_size (16 MiB, 00135).
	"eid_sign_state.value": "a 10 MiB PDF in base64 exceeds varchar's maximum; CHECK eid_sign_state_value_size bounds it",
}

func hygienePool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	return pool
}

// PostgreSQL indexes the parent side of a foreign key and not the child, so a
// parent row that is deleted or whose key is updated reads every child table in
// full. On this platform that is not theoretical: deleting a workspace
// after its grace period cascades into forty-odd tables.
func TestEveryForeignKeyCanBeLookedUp(t *testing.T) {
	pool := hygienePool(t)
	rows, err := pool.Query(context.Background(), `
		SELECT cls.relname || '(' || a.attname || ')'
		  FROM pg_constraint c
		  JOIN pg_class cls ON cls.oid = c.conrelid
		  JOIN pg_namespace n ON n.oid = cls.relnamespace
		  JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		 WHERE c.contype = 'f'
		   AND n.nspname IN ('registry', 'workspace', 'platform')
		   AND array_length(c.conkey, 1) = 1
		   AND NOT EXISTS (SELECT 1 FROM pg_index i
		                    WHERE i.indrelid = c.conrelid AND i.indkey[0] = c.conkey[1])
		 ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			t.Fatal(err)
		}
		if _, listed := foreignKeysWithoutAnIndex[key]; listed {
			continue
		}
		t.Errorf(`%s has no index.

Deleting the parent row reads this table in full, once per parent. Add

    CREATE INDEX idx_<table>_<column> ON <schema>.<table> (<column>);

or name it in foreignKeysWithoutAnIndex with the reason it does not need one.`, key)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// A string column says how long it may be, in its own type.
//
// `varchar(n)` rather than `text` with a CHECK, because the length is then part
// of the column's definition: \d shows it, information_schema carries it, and
// every client that reads the schema — a driver, a documentation generator, a
// migration reviewer — sees the same number without reading a constraint body.
// A CHECK protects too; it just only says so to whoever opens it.
//
// The Go side validates at the boundary and stays the primary control. This is
// the last wall, and it is the one that holds when a handler forgets.
func TestEveryStringColumnCarriesItsLength(t *testing.T) {
	pool := hygienePool(t)
	rows, err := pool.Query(context.Background(), `
		SELECT c.table_name || '.' || c.column_name
		  FROM information_schema.columns c
		  JOIN information_schema.tables t
		    ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		 -- Every schema that is not PostgreSQL's own, rather than a list of
		 -- ours. The schemas have been renamed and split three times (00079,
		 -- 00083, 00084); a list is one more place each of those has to
		 -- remember, and a schema added tomorrow would sit outside it.
		 -- public holds only goose's version tables.
		 WHERE c.table_schema NOT IN ('pg_catalog', 'information_schema')
		   AND c.table_schema NOT LIKE 'pg\_%'
		   AND c.data_type = 'text'
		   AND t.table_type = 'BASE TABLE'
		   -- Миграц биш, тест үүсгэсэн хүснэгтүүд. Бодлого амьд эсэхийг
		   -- шалгаад үлддэг хэдэн мөр бөгөөд энэ файлын дүрэм тэдэнд
		   -- хамаарахгүй: миграцаар үүсээгүй зүйлийг миграцаар засах
		   -- боломжгүй. Тэднийг оруулснаас болж энэ тест нь ямар багц
		   -- өмнө нь ажилласнаас хамаарч уначихдаг байв.
		   AND c.table_name NOT LIKE '%\_probe'
		 ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var column string
		if err := rows.Scan(&column); err != nil {
			t.Fatal(err)
		}
		if _, listed := columnsThatAreDeliberatelyText[column]; listed {
			continue
		}
		t.Errorf(`%s is text, so the schema does not say how long it may be.

Give the column its length:

    ALTER TABLE <schema>.<table> ALTER COLUMN <column> TYPE varchar(N);

or name it in columnsThatAreDeliberatelyText with the reason it has none.`, column)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
