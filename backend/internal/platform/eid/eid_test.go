/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package eid

import (
	"testing"
)

func TestUserEtsi(t *testing.T) {
	cases := map[string]string{
		"":              "",
		"   ":           "",
		"УБ99010112":    "PNOMN-УБ99010112",
		"  УБ99010112 ": "PNOMN-УБ99010112",
		"PNOMN-УБ1":     "PNOMN-УБ1",
		// An identifier that already carries the prefix is normalised, not
		// prefixed a second time — lower case is how a form sometimes sends it.
		"pnomn-ab12": "PNOMN-AB12",
	}
	for in, want := range cases {
		if got := UserEtsi(in); got != want {
			t.Errorf("UserEtsi(%q) = %q, want %q", in, got, want)
		}
	}
}
