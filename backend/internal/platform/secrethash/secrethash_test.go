package secrethash

import "testing"

// Stored hashes depend on this exact value; changing the algorithm or the
// encoding invalidates every session, link and client secret on disk.
func TestHexIsLowercaseSHA256(t *testing.T) {
	const want = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got := Hex("hello"); got != want {
		t.Fatalf("Hex(hello) = %s, want %s", got, want)
	}
}
