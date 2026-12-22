/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package security_test

import (
	"errors"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// A sealing key can be changed without every stored credential becoming
// unreadable on the same day: the old key stays readable as
// INTEGRATION_ENCRYPTION_KEY_PREVIOUS while what it sealed is sealed again.
// Nothing is ever sealed under it, and a deployment that sets no previous key
// behaves as it did when there was one key.

// sealingKeys sets the two variables and forgets what the process had
// resolved, now and when the test ends.
func sealingKeys(t *testing.T, current, previous string) {
	t.Helper()
	t.Setenv(security.EncryptionKeyEnv, current)
	t.Setenv(security.PreviousEncryptionKeyEnv, previous)
	security.ResetEncryptionKeyForTest()
	t.Cleanup(security.ResetEncryptionKeyForTest)
}

func sealUnder(t *testing.T, key, plaintext string) []byte {
	t.Helper()
	sealingKeys(t, key, "")
	sealed, err := security.Seal([]byte(plaintext))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	return sealed
}

func TestWhatTheOldKeySealedOpensAfterTheKeyIsRotated(t *testing.T) {
	sealed := sealUnder(t, "the-key-before-the-rotation", "ya29.a0-refresh-token")

	sealingKeys(t, "the-key-after-the-rotation", "the-key-before-the-rotation")
	opened, err := security.Open(sealed)
	if err != nil {
		t.Fatalf("open after the rotation: %v", err)
	}
	if string(opened) != "ya29.a0-refresh-token" {
		t.Fatalf("the rotation gave %q back", opened)
	}
	// And through the capability a module uses.
	if viaSealer, err := (security.Sealer{}).Open(sealed); err != nil || string(viaSealer) != "ya29.a0-refresh-token" {
		t.Fatalf("the published sealer gave %q, %v", viaSealer, err)
	}
}

// The previous key is read with and never written with: once it is removed,
// everything sealed during the rotation still opens.
func TestSealingDuringARotationUsesTheNewKey(t *testing.T) {
	sealingKeys(t, "the-key-after-the-rotation", "the-key-before-the-rotation")
	sealed, err := security.Seal([]byte("sealed-during-the-rotation"))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if opened, err := security.Open(sealed); err != nil || string(opened) != "sealed-during-the-rotation" {
		t.Fatalf("open with both keys set gave %q, %v", opened, err)
	}

	sealingKeys(t, "the-key-after-the-rotation", "")
	if opened, err := security.Open(sealed); err != nil || string(opened) != "sealed-during-the-rotation" {
		t.Fatalf("open after the previous key was removed gave %q, %v", opened, err)
	}

	sealingKeys(t, "the-key-before-the-rotation", "")
	if _, err := security.Open(sealed); err == nil {
		t.Fatal("what was sealed during the rotation opens under the old key alone")
	}
}

// A ciphertext neither key sealed is the failure it always was, word for word:
// callers and operators read that message.
func TestACiphertextNeitherKeyOpensFailsAsItDidWithOneKey(t *testing.T) {
	sealed := sealUnder(t, "a-key-this-deployment-never-had", "secret")

	sealingKeys(t, "the-key-after-the-rotation", "")
	_, withOneKey := security.Open(sealed)
	if withOneKey == nil {
		t.Fatal("open under the wrong key succeeded")
	}

	sealingKeys(t, "the-key-after-the-rotation", "the-key-before-the-rotation")
	opened, withTwoKeys := security.Open(sealed)
	if withTwoKeys == nil {
		t.Fatalf("open under two wrong keys succeeded with %q", opened)
	}
	if withTwoKeys.Error() != withOneKey.Error() {
		t.Errorf("with a previous key the failure reads %q, without one %q", withTwoKeys, withOneKey)
	}
}

// Unset is every deployment that is not rotating: a changed key still surfaces
// rather than decoding to something.
func TestWithoutAPreviousKeyARotatedKeyStillFails(t *testing.T) {
	sealed := sealUnder(t, "the-key-before-the-rotation", "secret")

	sealingKeys(t, "the-key-after-the-rotation", "")
	if _, err := security.Open(sealed); err == nil {
		t.Fatal("open under a changed key succeeded with no previous key set")
	}
}

// The previous key is not a key to store with. A deployment that has only it
// is a deployment with no key: sealing refuses, and so does opening.
func TestAPreviousKeyAloneIsNoKey(t *testing.T) {
	sealed := sealUnder(t, "the-key-before-the-rotation", "secret")

	sealingKeys(t, "", "the-key-before-the-rotation")
	if security.EncryptionConfigured() {
		t.Error("EncryptionConfigured is true with only a previous key set")
	}
	if _, err := security.Seal([]byte("secret")); !errors.Is(err, security.ErrNoEncryptionKey) {
		t.Fatalf("seal with only a previous key returned %v, want ErrNoEncryptionKey", err)
	}
	if _, err := security.Open(sealed); !errors.Is(err, security.ErrNoEncryptionKey) {
		t.Fatalf("open with only a previous key returned %v, want ErrNoEncryptionKey", err)
	}
}

// The previous key is read the way the current one is — base64, hex or a
// passphrase — so the value moved from one variable to the other keeps meaning
// the same key.
func TestThePreviousKeyIsReadLikeTheCurrentOne(t *testing.T) {
	const base64Key = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // 32 bytes
	sealed := sealUnder(t, base64Key, "secret")

	sealingKeys(t, "the-key-after-the-rotation", base64Key)
	if opened, err := security.Open(sealed); err != nil || string(opened) != "secret" {
		t.Fatalf("a base64 previous key gave %q, %v", opened, err)
	}
}
