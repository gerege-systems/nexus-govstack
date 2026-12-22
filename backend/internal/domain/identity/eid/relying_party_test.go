package eid_test

import (
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/identity/eid"
)

// A relying party set after boot — from /admin, or here the environment
// a stored value falls back to — is used at once, and the client is
// rebuilt only when the credentials change.
func TestTheRelyingPartyFollowsTheCredentials(t *testing.T) {
	// Production asks more of a relying party than being named
	// (config.EIDVerificationAllowed); that rule has its own tests.
	t.Setenv("ENVIRONMENT", "test")
	t.Setenv("EID_MOCK_MODE", "false")
	t.Setenv("EID_RP_UUID", "")
	t.Setenv("EID_RP_SECRET", "")
	service := eid.NewEIDService()
	if service.QRReady() || service.Mode() != "unconfigured" {
		t.Fatalf("no relying party: ready=%v mode=%s", service.QRReady(), service.Mode())
	}
	before := service.RP()

	t.Setenv("EID_RP_UUID", "6f1c2a8e-0000-4000-8000-000000000001")
	t.Setenv("EID_RP_SECRET", "s3cret")
	if !service.QRReady() || service.Mode() != "live" {
		t.Fatalf("a named relying party: ready=%v mode=%s", service.QRReady(), service.Mode())
	}
	after := service.RP()
	if after == before {
		t.Fatal("the client was not rebuilt for the new credentials")
	}
	if service.RP() != after {
		t.Fatal("the client was rebuilt with nothing changed")
	}
}
