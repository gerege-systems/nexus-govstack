/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// 00134: a colleague reads a person's name and address, not their secrets.
//
// `person_isolation` (00131) opens the whole row of "me, or somebody I work
// with", and 00029's grant was the whole table, so until 00134 anybody in an
// workspace could read a colleague's password_hash and the national
// identifiers eID handed over. The row stays open; the columns do not. What is
// one's own — the hash a password change compares against, the eID record the
// profile and the signing module read, the link a profile writes — goes
// through three SECURITY DEFINER functions that answer only for the session's
// own person.
//
// Every check runs after SET LOCAL ROLE gerege_nexus_workspace: from the login
// role a revoked grant and a granted one look identical, and the functions
// deliberately check nothing on the platform path.
func TestAColleagueDoesNotReadAUsersSecrets(t *testing.T) {
	pool := userPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	stamp := time.Now().UnixNano()
	var workspace, me, colleague string
	if err := tx.QueryRow(ctx,
		`INSERT INTO registry.workspaces (slug, name) VALUES ($1, $1) RETURNING id::text`,
		fmt.Sprintf("secrets-%d", stamp)).Scan(&workspace); err != nil {
		t.Fatalf("set up: %v", err)
	}
	for who, into := range map[string]*string{"me": &me, "colleague": &colleague} {
		if err := tx.QueryRow(ctx,
			`INSERT INTO registry.users (email, password_hash, name) VALUES ($1, $2, $3) RETURNING id::text`,
			fmt.Sprintf("%s-%d@secrets.test", who, stamp), "hash-of-"+who, who).Scan(into); err != nil {
			t.Fatalf("set up: %v", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO workspace.members (workspace_id, user_id) VALUES ($1::uuid, $2::uuid)`,
			workspace, *into); err != nil {
			t.Fatalf("make a membership: %v", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO registry.user_eid_identities
			     (user_id, civil_id, reg_number, user_etsi, document_number, given_name, surname, claims)
			 VALUES ($1::uuid, $2, $3, $4, $5, $6, 'Surname', $7::jsonb)`,
			// reg_number is varchar(32): a nanosecond stamp plus the name overflows it.
			*into, "civil-"+who, fmt.Sprintf("reg-%s-%d", who, stamp%1_000_000_000), fmt.Sprintf("PNOMN-civil-%s-%d", who, stamp),
			"doc-"+who, who, fmt.Sprintf(`{"phone": "%s"}`, who)); err != nil {
			t.Fatalf("link an eID identity: %v", err)
		}
	}

	if _, err := tx.Exec(ctx, `SET LOCAL ROLE gerege_nexus_workspace`); err != nil {
		t.Fatalf("become the workspace role: %v", err)
	}
	bindSession(t, tx, workspace, me)

	// What stayed: the rights screen and the audit names read a colleague.
	var name string
	if err := tx.QueryRow(ctx,
		`SELECT name FROM (SELECT id, email, name FROM registry.users WHERE id = $1::uuid) u`,
		colleague).Scan(&name); err != nil || name != "colleague" {
		t.Fatalf("a colleague's id, email and name are no longer readable: %q %v", name, err)
	}
	var etsi string
	if err := tx.QueryRow(ctx,
		`SELECT user_etsi FROM (SELECT user_id, user_etsi, given_name, surname, linked_at, last_seen_at
		                            FROM registry.user_eid_identities WHERE user_id = $1::uuid) e`,
		colleague).Scan(&etsi); err != nil || etsi == "" {
		t.Fatalf("a colleague's eID name and user_etsi are no longer readable: %q %v", etsi, err)
	}

	// What went — for a colleague and for oneself alike, because a column
	// grant does not know whose row it is. One's own is asked through the
	// functions below.
	for _, probe := range []string{
		`SELECT password_hash FROM registry.users WHERE id = $1::uuid`,
		`SELECT civil_id FROM registry.user_eid_identities WHERE user_id = $1::uuid`,
		`SELECT reg_number FROM registry.user_eid_identities WHERE user_id = $1::uuid`,
		`SELECT document_number FROM registry.user_eid_identities WHERE user_id = $1::uuid`,
		`SELECT claims FROM registry.user_eid_identities WHERE user_id = $1::uuid`,
	} {
		for who, id := range map[string]string{"a colleague": colleague, "oneself": me} {
			if !denied(t, tx, probe, id) {
				t.Errorf("%s is readable on the workspace role for %s; 00134's column grant is missing", probe, who)
			}
		}
	}

	// One's own, through the functions.
	var hash string
	var chosen bool
	if err := tx.QueryRow(ctx,
		`SELECT password_hash, password_set FROM registry.own_password($1::uuid)`, me).Scan(&hash, &chosen); err != nil {
		t.Fatalf("a person cannot read their own password hash: %v", err)
	}
	if hash != "hash-of-me" || chosen {
		t.Errorf("own_password answered %q chosen=%v, want the caller's own hash and no chosen password", hash, chosen)
	}
	var civil, reg, document, claims string
	if err := tx.QueryRow(ctx,
		`SELECT civil_id, reg_number, document_number, claims::text FROM registry.own_eid_identity($1::uuid)`, me).
		Scan(&civil, &reg, &document, &claims); err != nil {
		t.Fatalf("a person cannot read their own eID identity: %v", err)
	}
	if civil != "civil-me" || document != "doc-me" || !strings.Contains(claims, `"me"`) {
		t.Errorf("own_eid_identity answered civil=%q document=%q claims=%s, want the caller's own", civil, document, claims)
	}

	// And not a colleague's through them either.
	if !denied(t, tx, `SELECT password_hash FROM registry.own_password($1::uuid)`, colleague) {
		t.Error("own_password hands out a colleague's password hash")
	}
	if !denied(t, tx, `SELECT civil_id FROM registry.own_eid_identity($1::uuid)`, colleague) {
		t.Error("own_eid_identity hands out a colleague's eID identity")
	}

	// Linking an eID from the profile still works, and keeps what eID did not
	// send this time (writeEIDLink's COALESCEs), and is one's own to do. The
	// identity named is the caller's own — naming the colleague's person_etsi
	// would collide on idx_user_eid_identities_etsi, which is the schema
	// refusing to hand one citizen to two accounts, not this function.
	var written int
	if err := tx.QueryRow(ctx,
		`SELECT registry.link_eid_identity($1::uuid, '', $2::varchar, $3::varchar, 'Given again', '', '{"again": true}'::jsonb)`,
		me, fmt.Sprintf("reg-me-%d", stamp%1_000_000_000), fmt.Sprintf("PNOMN-civil-me-%d", stamp)).Scan(&written); err != nil {
		t.Fatalf("a person cannot refresh their own eID link: %v", err)
	}
	if written != 1 {
		t.Errorf("refreshing one's own eID link wrote %d rows, want 1", written)
	}
	if err := tx.QueryRow(ctx,
		`SELECT civil_id, claims::text FROM registry.own_eid_identity($1::uuid)`, me).Scan(&civil, &claims); err != nil {
		t.Fatal(err)
	}
	if civil != "civil-me" || !strings.Contains(claims, "again") {
		t.Errorf("after the refresh civil=%q claims=%s; the civil id must stay and the claims must be the new ones", civil, claims)
	}
	if !denied(t, tx,
		`SELECT registry.link_eid_identity($1::uuid, 'civil-colleague', '', 'PNOMN-planted', '', '', '{}'::jsonb)`,
		colleague) {
		t.Error("a person can rewrite a colleague's eID link through link_eid_identity")
	}
}

// The grant names every column but the secret ones, and is checked against
// the schema rather than the migration's text: a column added later without a
// grant fails here instead of as a screen that quietly stopped reading.
func TestTheWorkspaceRoleReadsEveryColumnButTheSecrets(t *testing.T) {
	pool := userPool(t)
	ctx := context.Background()

	for table, secret := range map[string]map[string]bool{
		"users":               {"password_hash": true},
		"user_eid_identities": {"civil_id": true, "reg_number": true, "document_number": true, "claims": true},
	} {
		var wholeTable bool
		if err := pool.QueryRow(ctx,
			`SELECT has_table_privilege('gerege_nexus_workspace', $1, 'SELECT')`, "registry."+table).Scan(&wholeTable); err != nil {
			t.Fatal(err)
		}
		if wholeTable {
			t.Errorf("the workspace role holds SELECT on the whole of registry.%s", table)
		}

		rows, err := pool.Query(ctx,
			`SELECT column_name::text,
			        has_column_privilege('gerege_nexus_workspace', ('registry.' || $1)::regclass, column_name::text, 'SELECT')
			   FROM information_schema.columns
			  WHERE table_schema = 'registry' AND table_name = $1`, table)
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for rows.Next() {
			var column string
			var readable bool
			if err := rows.Scan(&column, &readable); err != nil {
				t.Fatal(err)
			}
			checked++
			switch {
			case secret[column] && readable:
				t.Errorf("registry.%s.%s is readable on the workspace role", table, column)
			case !secret[column] && !readable:
				t.Errorf("registry.%s.%s is not readable on the workspace role; a migration added it without a column grant (00134)", table, column)
			}
		}
		rows.Close()
		if checked == 0 {
			t.Fatalf("registry.%s has no columns; this test is asserting nothing", table)
		}
	}
}
