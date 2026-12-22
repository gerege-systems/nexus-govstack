// Package secrethash is the one way a server-minted token or secret becomes
// the value stored in its place.
//
// SHA-256 rather than a slow KDF on purpose: every input is a full-entropy
// random string the server generated, not a password a human chose, so there
// is no dictionary for a work factor to defend against.
//
// The input is hashed exactly as given. Callers that normalise (case folding,
// trimming, removing separators) do so before calling, so stored hashes keep
// matching.
package secrethash

import (
	"crypto/sha256"
	"encoding/hex"
)

// Hex returns the lowercase hex SHA-256 of s.
func Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
