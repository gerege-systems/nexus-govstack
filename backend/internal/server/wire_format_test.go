/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTimestampsGoOutInUTC(t *testing.T) {
	before := time.Local
	t.Cleanup(func() { time.Local = before })
	time.Local = time.FixedZone("Asia/Ulaanbaatar", 8*60*60)
	useUTC()
	// What pgx does with a timestamptz: an instant, read in time.Local.
	out, err := json.Marshal(time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `"1970-01-01T00:00:00Z"` {
		t.Fatalf("a timestamp goes out as %s", out)
	}
}

func TestATLSPairIsWholeOrAbsent(t *testing.T) {
	for _, tc := range []struct {
		cert, key string
		ok        bool
	}{{"", "", true}, {"c", "k", true}, {"c", "", false}, {"", "k", false}} {
		_, _, err := tlsFiles(func(name string) string {
			if strings.Contains(name, "CERT") {
				return tc.cert
			}
			return tc.key
		})
		if (err == nil) != tc.ok {
			t.Errorf("cert %q, key %q: %v", tc.cert, tc.key, err)
		}
	}
}
