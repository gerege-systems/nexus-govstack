package eid

import (
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
)

// The e-Government screen reports what the deployment actually does: e-ID is
// live when a relying party is registered (that is what QR and push sign-in
// use), whatever the retired OAuth secret says, and the endpoint shown is the
// one those calls go to.
func TestModeFollowsTheRelyingParty(t *testing.T) {
	// Production asks more of a relying party than being named
	// (config.EIDVerificationAllowed); that rule has its own tests.
	t.Setenv("ENVIRONMENT", "test")
	t.Setenv("EID_MOCK_MODE", "")
	t.Setenv("EID_CLIENT_SECRET", "")
	t.Setenv("EID_RP_UUID", "11111111-1111-4111-8111-111111111111")
	svc := NewEIDService()
	if got := svc.Mode(); got != "live" {
		t.Errorf("with a relying party registered the screen says %q", got)
	}
	if got := svc.Endpoint(); got != config.EIDBaseURL() {
		t.Errorf("the endpoint shown is %q, not the relying party's %q", got, config.EIDBaseURL())
	}

	t.Setenv("EID_RP_UUID", "")
	t.Setenv("EID_CLIENT_SECRET", "a-retired-oauth-secret")
	if got := NewEIDService().Mode(); got != "unconfigured" {
		t.Errorf("with only the retired OAuth secret the screen says %q", got)
	}
}
