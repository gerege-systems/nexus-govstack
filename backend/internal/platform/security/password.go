/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package security

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

// Hashing a password, for whoever is doing the hashing.
//
// Every account does, through this one function: the one thing two sign-in
// paths are not allowed to differ on is how a password is stored — two
// answers to that question is one deployment where half the passwords are
// weaker and nothing says which half.
//
// So it is here rather than in either plane: the cost is a single decision, and
// changing it changes it for everybody.
//
// New passwords are argon2id. It is the algorithm a password hash should be
// today for the reason bcrypt is not: bcrypt's work factor buys processor time
// and nothing else, and the machines that guess passwords are graphics cards
// with thousands of cores and very little memory each. argon2id makes each
// guess cost memory as well, which is the part that does not parallelise
// cheaply. It is also what OWASP names first, with the parameters below.
//
// Hashes already written stay readable. bcrypt verification is kept for exactly
// that reason and for no other: a deployment with existing accounts must not
// have to reset every password to take this change, and NeedsRehash lets a
// sign-in replace the old hash with the new one for the person who just proved
// they know the password. Nothing writes bcrypt any more.
const (
	// The OWASP baseline for argon2id: 19 MiB, two passes, one lane.
	//
	// Memory is the parameter that matters and 19 MiB is deliberately modest —
	// this platform runs on one small server, sign-in is rate limited to five
	// attempts a minute per address, and a figure that makes a login cost more
	// than the request it precedes is a figure somebody turns off. Raising it
	// later needs no migration: NeedsRehash rewrites each hash at the next
	// sign-in.
	argonMemory  = 19 * 1024
	argonTime    = 2
	argonKeyLen  = 32
	argonSaltLen = 16

	// The range a stored key's length may be in. HashPassword writes
	// argonKeyLen; these bound what CheckPasswordHash will derive against a
	// value that came out of a column.
	argonMinKeyLen = 16
	argonMaxKeyLen = 64

	// The ceilings a stored hash's cost may name. The parameters travel inside
	// the string, and the string is read from a column: without a ceiling one
	// row decides how much memory and processor time a sign-in spends. They
	// sit well above what HashPassword writes (and above OWASP's and RFC
	// 9106's low-memory figures), so the cost can still be raised; a hash
	// beyond them is refused before anything is derived.
	argonMaxMemory = 64 * 1024 // KiB
	argonMaxTime   = 10
	argonMaxLanes  = 16

	// The range a stored salt's length may be in. HashPassword writes
	// argonSaltLen; eight bytes is RFC 9106's minimum.
	argonMinSaltLen = 8
	argonMaxSaltLen = 64
)

// errArgonOutOfRange is a stored hash whose cost parameters are outside what
// this build will derive.
var errArgonOutOfRange = errors.New("argon2 parameters out of range")

// argonLanes is the parallelism parameter, kept at one lane unless the machine
// has cores to spare. It is read into the hash string either way, so a hash
// written on one machine verifies on another.
func argonLanes() uint8 {
	if runtime.NumCPU() >= 4 {
		return 2
	}
	return 1
}

// HashPassword returns an argon2id hash in the PHC string format:
//
//	$argon2id$v=19$m=19456,t=2,p=1$<salt>$<key>
//
// Ninety-odd characters, which registry.users.password_hash (255) holds with
// room to spare.
func HashPassword(password string) (string, error) {
	return hashWith([]byte(password), argonMemory, argonTime)
}

// UnusablePasswordHash is what fills registry.users.password_hash for an
// account nobody has chosen a password for — one opened by e-ID, by a federated
// provider, or by an operator's invitation.
//
// The column is NOT NULL, so something has to be there, and the only safe
// something is the hash of a value no one knows: 256 bits of crypto/rand, hex
// encoded (64 bytes, inside bcrypt's old 72-byte limit and far inside
// argon2id's), used once and never recorded. Anything derived instead — from
// the subject, from a key the deployment holds — is a credential for whoever
// can repeat the derivation. The e-ID path did exactly that until 2026-09-13:
// its preimage was an HMAC under EID_RP_SECRET, so holding that secret was
// holding every citizen's password the moment username sign-in was switched on.
//
// It lives here, beside HashPassword, so that the three paths that need it
// share one answer instead of three copies that can drift apart.
func UnusablePasswordHash() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		// No predictable fallback: a placeholder somebody can guess is the
		// exact failure this function exists to prevent.
		return "", fmt.Errorf("read an unusable password: %w", err)
	}
	return HashPassword(hex.EncodeToString(buf))
}

// hashWith is the one place a hash is written. The parameters travel inside the
// string, so CheckPasswordHash verifies both kinds without being told which it
// is holding — and a cost raised later still verifies what was written before.
func hashWith(secret []byte, memory, time uint32) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("read a salt: %w", err)
	}
	lanes := argonLanes()
	key := argon2.IDKey(secret, salt, time, memory, lanes, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, memory, time, lanes,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key)), nil
}

// CheckPasswordHash reports whether the password is the one behind the hash,
// in whichever format the hash was written.
//
// A hash it cannot parse is a failed comparison rather than an error: the one
// caller is a sign-in, the answer it can act on is yes or no, and a stored
// value nobody wrote — an empty column, a truncated row — must not become a
// way in.
func CheckPasswordHash(password, hash string) bool {
	if strings.HasPrefix(hash, "$argon2id$") {
		return checkArgon2id(password, hash)
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// NeedsRehash reports whether a hash that has just verified should be replaced.
//
// True for every bcrypt hash, and for an argon2id hash written with weaker
// parameters than this build uses. The caller holds the plaintext exactly once
// — in the request that just proved it — so this is the only moment the
// upgrade is free.
func NeedsRehash(hash string) bool {
	if !strings.HasPrefix(hash, "$argon2id$") {
		return true
	}
	memory, time, _, err := argonParams(hash)
	if err != nil {
		return true
	}
	return memory < argonMemory || time < argonTime
}

func checkArgon2id(password, hash string) bool {
	memory, timeCost, lanes, err := argonParams(hash)
	if err != nil {
		if errors.Is(err, errArgonOutOfRange) {
			refusedStoredHash("cost parameters out of range")
		}
		return false
	}
	fields := strings.Split(hash, "$")
	salt, err := base64.RawStdEncoding.DecodeString(fields[4])
	if err != nil {
		return false
	}
	if len(salt) < argonMinSaltLen || len(salt) > argonMaxSaltLen {
		refusedStoredHash("salt length out of range")
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(fields[5])
	if err != nil {
		return false
	}
	// The stored key's length decides how much key to derive, and it is read
	// from a column — so it is bounded here rather than trusted. Sixteen bytes
	// is below anything this package has ever written; sixty-four is above it,
	// and a value outside that range is a row nobody made.
	if len(want) < argonMinKeyLen || len(want) > argonMaxKeyLen {
		refusedStoredHash("key length out of range")
		return false
	}
	// #nosec G115 -- the length is bounded to [16, 64] three lines above, which
	// is the check the rule is asking for; it cannot see it.
	got := argon2.IDKey([]byte(password), salt, timeCost, memory, lanes, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// refusedStoredHash says, once per refused comparison, that a stored hash was
// not derived against. The reason only: the hash, its salt and its key are not
// for the log, and the caller answers as it does for any wrong password.
func refusedStoredHash(reason string) {
	slog.Warn("a stored password hash was refused without being derived", "reason", reason)
}

// argonParams reads m, t and p back out of a PHC string.
func argonParams(hash string) (memory, timeCost uint32, lanes uint8, err error) {
	// $ argon2id $ v=19 $ m=,t=,p= $ salt $ key — six fields, the first empty.
	fields := strings.Split(hash, "$")
	if len(fields) != 6 || fields[1] != "argon2id" {
		return 0, 0, 0, errors.New("not an argon2id hash")
	}
	var version int
	if _, err := fmt.Sscanf(fields[2], "v=%d", &version); err != nil || version != argon2.Version {
		return 0, 0, 0, errors.New("unsupported argon2 version")
	}
	var parallelism uint8
	if _, err := fmt.Sscanf(fields[3], "m=%d,t=%d,p=%d", &memory, &timeCost, &parallelism); err != nil {
		return 0, 0, 0, errors.New("unreadable argon2 parameters")
	}
	if memory == 0 || timeCost == 0 || parallelism == 0 ||
		memory > argonMaxMemory || timeCost > argonMaxTime || parallelism > argonMaxLanes {
		return 0, 0, 0, errArgonOutOfRange
	}
	return memory, timeCost, parallelism, nil
}
