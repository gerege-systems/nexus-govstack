package eid

import (
	"context"
	"testing"

	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

type sessionRP struct {
	coreeid.Client
	verified bool
}

func (f sessionRP) Session(context.Context, string, int) (*coreeid.SessionResult, error) {
	return &coreeid.SessionResult{State: coreeid.StateComplete, Identity: &coreeid.Identity{
		CivilID: "100000000017", NationalID: "АА90010111", Verified: f.verified,
	}}, nil
}

// VerifiedStatus is what the verifier found. It was a constant true, which
// made every `!VerifiedStatus` refusal in the platform dead code.
func TestVerifiedStatusIsTheVerifiersAnswer(t *testing.T) {
	t.Setenv("GEREGE_API_URL", "")
	for _, verified := range []bool{false, true} {
		svc := NewEIDServiceWith(sessionRP{verified: verified}, coreeid.VerifyEnforce)
		got, err := svc.Poll(context.Background(), "s1")
		if err != nil || got.Identity == nil {
			t.Fatalf("poll: %+v %v", got, err)
		}
		if got.Identity.VerifiedStatus != verified {
			t.Fatalf("verifier said %v, identity says %v", verified, got.Identity.VerifiedStatus)
		}
		if svc.Admissible(got.Identity) != verified {
			t.Fatalf("enforce admitted=%v for verified=%v", svc.Admissible(got.Identity), verified)
		}
	}
}

// Only a deployment that asked for less than enforce admits an unverified
// approval; production refuses to start in that state without an override.
func TestAdmissibleFollowsTheRequestedMode(t *testing.T) {
	unverified := &EIDIdentity{VerifiedStatus: false}
	for mode, want := range map[coreeid.VerifyMode]bool{
		coreeid.VerifyEnforce: false, coreeid.VerifyWarn: true, coreeid.VerifyOff: true,
	} {
		if got := NewEIDServiceWith(nil, mode).Admissible(unverified); got != want {
			t.Errorf("mode %s admitted an unverified identity: %v, want %v", mode, got, want)
		}
	}
	if NewEIDServiceWith(nil, coreeid.VerifyWarn).Admissible(nil) {
		t.Error("no identity was admitted")
	}
}

// An enforce whose trust store could not be built still refuses: what decides
// is the mode that was asked for, not the one the client fell back to.
func TestEnforceIsReadFromTheRequestNotTheFallback(t *testing.T) {
	t.Setenv("EID_VERIFY_RESPONSE", "enforce")
	if _, accept := verificationFromEnv(); accept {
		t.Fatal("enforce accepts unverified approvals")
	}
	t.Setenv("EID_VERIFY_RESPONSE", "")
	if _, accept := verificationFromEnv(); !accept {
		t.Fatal("the development default (warn) refuses unverified approvals")
	}
}
