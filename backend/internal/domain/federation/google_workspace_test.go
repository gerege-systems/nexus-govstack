package federation

import "testing"

// GOOGLE_LOGIN_TENANT was read and logged as "provisioning_tenant" but never
// used: a first Google sign-in waits on e-ID and provisions nobody. The
// setting is gone rather than left to suggest otherwise.
func TestGoogleConfigNamesNoProvisioningWorkspace(t *testing.T) {
	t.Setenv("GOOGLE_LOGIN_CLIENT_ID", "client")
	t.Setenv("GOOGLE_LOGIN_TENANT", "demo")
	if slug := GoogleLoginConfig().WorkspaceSlug; slug != "" {
		t.Errorf("Google sign-in claims to provision into %q", slug)
	}
}
