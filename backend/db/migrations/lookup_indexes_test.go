/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package migrations_test

import (
	"context"
	"testing"
)

// Columns a request looks a row up by, which no key or foreign key indexes on
// its own (00207). TestEveryForeignKeyCanBeLookedUp cannot see these: neither
// is a reference, each is a value that arrives from outside — a register
// number read from an e-ID, an address an administrator typed — and the row
// is found by it.
var lookupColumns = []struct{ table, column, why string }{
	{"registry.user_eid_identities", "reg_number",
		"accounts/preregister.go finds a person by register number, on pre-registration and on a first e-ID sign-in"},
	{"workspace.member_invitations", "email",
		"accounts/invitations.go finds the open invitations to a person's verified e-mail address"},
}

func TestTheLookupColumnsAreIndexed(t *testing.T) {
	pool := hygienePool(t)
	for _, want := range lookupColumns {
		var indexed bool
		if err := pool.QueryRow(context.Background(), `
			SELECT EXISTS (
			    SELECT 1 FROM pg_index i
			      JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = i.indkey[0]
			     WHERE i.indrelid = $1::text::regclass AND a.attname::text = $2::text
			       AND i.indisvalid AND i.indpred IS NULL)`,
			want.table, want.column).Scan(&indexed); err != nil {
			t.Fatalf("read the indexes of %s: %v", want.table, err)
		}
		if !indexed {
			t.Errorf("%s has no index led by %s: %s", want.table, want.column, want.why)
		}
	}
}
