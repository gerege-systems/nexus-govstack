/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

func withEncryptionKey(t *testing.T, key string) {
	t.Helper()
	t.Setenv(security.EncryptionKeyEnv, key)
	security.ResetEncryptionKeyForTest()
	t.Cleanup(security.ResetEncryptionKeyForTest)
}

func TestSigningKeyIsSealedAndOpensAgain(t *testing.T) {
	withEncryptionKey(t, "test-passphrase-for-signing-keys")
	const pemText = "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n"

	stored, err := sealPrivateKey(pemText)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, sealedPrefix) || strings.Contains(stored, "BEGIN") {
		t.Fatalf("the stored key is not sealed: %q", stored)
	}
	opened, legacy, err := openPrivateKey(stored)
	if err != nil || legacy || opened != pemText {
		t.Fatalf("open = %q, legacy=%v, err=%v", opened, legacy, err)
	}
}

func TestALegacyPlaintextKeyIsReadAndMarkedForResealing(t *testing.T) {
	withEncryptionKey(t, "test-passphrase-for-signing-keys")
	const pemText = "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n"
	opened, legacy, err := openPrivateKey(pemText)
	if err != nil || !legacy || opened != pemText {
		t.Fatalf("open = %q, legacy=%v, err=%v", opened, legacy, err)
	}
}

func TestASealedKeyDoesNotOpenUnderAnotherEncryptionKey(t *testing.T) {
	withEncryptionKey(t, "the-first-key")
	stored, err := sealPrivateKey("-----BEGIN PRIVATE KEY-----\n")
	if err != nil {
		t.Fatal(err)
	}
	withEncryptionKey(t, "the-second-key")
	if _, _, err := openPrivateKey(stored); err == nil {
		t.Fatal("a key sealed under one encryption key opened under another")
	}
}

func TestProductionRefusesToStoreAnUnsealedKey(t *testing.T) {
	withEncryptionKey(t, "")
	t.Setenv("ENVIRONMENT", "production")
	if _, err := sealPrivateKey("-----BEGIN PRIVATE KEY-----\n"); err == nil {
		t.Fatal("production stored a private key in the clear")
	}
	t.Setenv("ENVIRONMENT", "development")
	stored, err := sealPrivateKey("-----BEGIN PRIVATE KEY-----\n")
	if err != nil || !strings.HasPrefix(stored, "-----BEGIN") {
		t.Fatalf("development without a key should keep working: %q %v", stored, err)
	}
}

func TestARetiredKeyLeavesTheJWKSAfterItsGrace(t *testing.T) {
	now := time.Now()
	recent := now.Add(-accessTokenTTL)
	old := now.Add(-retiredKeyGrace - time.Minute)
	cases := []struct {
		name string
		key  publishedKey
		want bool
	}{
		{"active", publishedKey{Info: SigningKeyInfo{Active: true}}, true},
		{"retired before retired_at was kept", publishedKey{}, true},
		{"retired within the grace", publishedKey{Info: SigningKeyInfo{RetiredAt: &recent}}, true},
		{"retired past the grace", publishedKey{Info: SigningKeyInfo{RetiredAt: &old}}, false},
	}
	for _, c := range cases {
		if got := c.key.inJWKS(now); got != c.want {
			t.Errorf("%s: inJWKS = %v, want %v", c.name, got, c.want)
		}
	}
	if retiredKeyGrace <= accessTokenTTL+keyCacheTTL {
		t.Error("the grace must outlast every id_token and every replica's cached key")
	}
}
