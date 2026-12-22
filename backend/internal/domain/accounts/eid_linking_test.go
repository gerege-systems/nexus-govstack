package accounts

import (
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// The JIT preimage was once the digest plus a ":eid-only" suffix — 73 bytes
// against bcrypt's hard 72 — so every first-time e-ID sign-in died at account
// creation and the citizen read the library's complaint in the e-ID card.
//
// The digest is no longer a preimage at all (eid_password.go), but it must
// still hash: legacy accounts are recognised by verifying their stored hash
// against it.
func TestEIDLinkingDigestHashesUnderBcrypt(t *testing.T) {
	subjects := []string{"AA90010111", "CID-99887766", strings.Repeat("Ө", 64)}
	for _, subject := range subjects {
		digest := eidLinkingDigest("linking-key", subject)
		if len(digest) != 64 {
			t.Fatalf("digest for %q is %d bytes, want 64", subject, len(digest))
		}
		if len(digest) > 72 {
			t.Fatalf("digest for %q exceeds bcrypt's 72-byte input limit", subject)
		}
		if _, err := auth.HashPassword(digest); err != nil {
			t.Fatalf("bcrypt rejected the digest for %q: %v", subject, err)
		}
	}
}

// The digest is the account's identity across sign-ins, so it has to be stable
// for one subject and distinct between two.
func TestEIDLinkingDigestIsStableAndSubjectBound(t *testing.T) {
	if a, b := eidLinkingDigest("k", "AA90010111"), eidLinkingDigest("k", "AA90010111"); a != b {
		t.Errorf("same key and subject produced different digests: %s vs %s", a, b)
	}
	if a, b := eidLinkingDigest("k", "AA90010111"), eidLinkingDigest("k", "AA90010112"); a == b {
		t.Error("two subjects share a digest, so they would share an account")
	}
	if a, b := eidLinkingDigest("k1", "AA90010111"), eidLinkingDigest("k2", "AA90010111"); a == b {
		t.Error("the linking key does not affect the digest")
	}
}

// Audit №30: the account key defaults to the RP secret, so nothing changes on a
// deployment that has not set it, and once set it keeps every digest where it
// was while the RP secret rotates underneath.
func TestTheAccountKeyOutlivesAnRPSecretRotation(t *testing.T) {
	const subject = "AA90010111"
	t.Setenv(EIDAccountKeyEnv, "")
	t.Setenv("EID_RP_SECRET", "rp-secret-1")
	if got, want := eidLinkingDigest(eidAccountKey(), subject), eidLinkingDigest("rp-secret-1", subject); got != want {
		t.Fatalf("unset EID_ACCOUNT_KEY changed the digest: %s, want %s", got, want)
	}
	before := eidLinkingDigest(eidAccountKey(), subject)

	t.Setenv(EIDAccountKeyEnv, "rp-secret-1")
	t.Setenv("EID_RP_SECRET", "rp-secret-2")
	if after := eidLinkingDigest(eidAccountKey(), subject); after != before {
		t.Fatalf("rotating EID_RP_SECRET moved the digest with EID_ACCOUNT_KEY pinned: %s, want %s", after, before)
	}

	t.Setenv(EIDAccountKeyEnv, "")
	t.Setenv("EID_RP_SECRET", "")
	if eidAccountKey() != "" {
		t.Fatal("an account key appeared from nowhere")
	}
}
