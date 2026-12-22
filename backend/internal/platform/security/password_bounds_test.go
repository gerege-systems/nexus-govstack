/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package security

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

// argonHashOf writes the PHC string for a password under the given parameters
// the way any argon2id implementation would. The key in it is the right one,
// so a hash refused below is refused for its parameters and for nothing else.
func argonHashOf(password string, saltLen int, memory, time uint32, lanes uint8, keyLen uint32) string {
	salt := bytes.Repeat([]byte{0x5a}, saltLen)
	key := argon2.IDKey([]byte(password), salt, time, memory, lanes, keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, memory, time, lanes,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

// The cost of a comparison is named by the stored hash, and the stored hash is
// a column: each parameter is believed up to its ceiling and not one step past.
func TestAStoredHashIsDerivedOnlyInsideTheParameterBounds(t *testing.T) {
	const password = "the right password"
	// Small where the case is not about that parameter, so the table is cheap.
	const memory, time, lanes, saltLen, keyLen = 256, 1, 1, argonSaltLen, argonKeyLen

	cases := []struct {
		name     string
		hash     string
		verifies bool
	}{
		{"what this build writes", argonHashOf(password, argonSaltLen, argonMemory, argonTime, argonLanes(), argonKeyLen), true},

		{"memory at the ceiling", argonHashOf(password, saltLen, argonMaxMemory, time, lanes, keyLen), true},
		{"memory above the ceiling", argonHashOf(password, saltLen, argonMaxMemory+1, time, lanes, keyLen), false},

		{"time at the ceiling", argonHashOf(password, saltLen, memory, argonMaxTime, lanes, keyLen), true},
		{"time above the ceiling", argonHashOf(password, saltLen, memory, argonMaxTime+1, lanes, keyLen), false},

		{"lanes at the ceiling", argonHashOf(password, saltLen, memory, time, argonMaxLanes, keyLen), true},
		{"lanes above the ceiling", argonHashOf(password, saltLen, memory, time, argonMaxLanes+1, keyLen), false},

		{"salt at the minimum", argonHashOf(password, argonMinSaltLen, memory, time, lanes, keyLen), true},
		{"salt below the minimum", argonHashOf(password, argonMinSaltLen-1, memory, time, lanes, keyLen), false},
		{"salt at the maximum", argonHashOf(password, argonMaxSaltLen, memory, time, lanes, keyLen), true},
		{"salt above the maximum", argonHashOf(password, argonMaxSaltLen+1, memory, time, lanes, keyLen), false},

		{"key at the minimum", argonHashOf(password, saltLen, memory, time, lanes, argonMinKeyLen), true},
		{"key below the minimum", argonHashOf(password, saltLen, memory, time, lanes, argonMinKeyLen-1), false},
		{"key at the maximum", argonHashOf(password, saltLen, memory, time, lanes, argonMaxKeyLen), true},
		{"key above the maximum", argonHashOf(password, saltLen, memory, time, lanes, argonMaxKeyLen+1), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CheckPasswordHash(password, tc.hash); got != tc.verifies {
				t.Errorf("CheckPasswordHash = %v, want %v", got, tc.verifies)
			}
			// Inside the bounds or not, a wrong password never verifies.
			if CheckPasswordHash("a wrong password", tc.hash) {
				t.Error("a wrong password verified")
			}
		})
	}
}

// A hash outside the bounds is a wrong password to the caller and one line to
// the operator — a line that names the reason and nothing of the hash.
func TestARefusedStoredHashIsLoggedOnceWithoutTheHash(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const password = "the right password"
	inside := argonHashOf(password, argonSaltLen, 256, 1, 1, argonKeyLen)
	if CheckPasswordHash("a wrong password", inside) {
		t.Fatal("a wrong password verified")
	}
	if logged.Len() != 0 {
		t.Fatalf("an ordinary wrong password was logged as a refused hash: %s", logged.String())
	}

	outside := argonHashOf(password, argonSaltLen, 256, argonMaxTime+1, 1, argonKeyLen)
	if CheckPasswordHash(password, outside) {
		t.Fatal("a hash above the time ceiling verified")
	}
	out := logged.String()
	if got := strings.Count(out, "a stored password hash was refused"); got != 1 {
		t.Fatalf("the refusal was logged %d times, want once: %s", got, out)
	}
	fields := strings.Split(outside, "$")
	for _, secret := range []string{outside, fields[4], fields[5]} {
		if strings.Contains(out, secret) {
			t.Errorf("the log line carries part of the stored hash: %s", out)
		}
	}
}
