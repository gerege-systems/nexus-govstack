package oauthserver

import (
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
)

func TestSecretMatches(t *testing.T) {
	stored := secrethash.Hex("correct horse")
	if !secretMatches(&stored, "correct horse") {
		t.Error("the right secret was refused")
	}
	for _, presented := range []string{"", "correct hors", "correct horse ", "Correct horse"} {
		if secretMatches(&stored, presented) {
			t.Errorf("%q was accepted", presented)
		}
	}
	// A public client has no secret; nothing presented may match it, not even
	// the empty string.
	if secretMatches(nil, "") {
		t.Error("a client without a stored secret matched")
	}
}
