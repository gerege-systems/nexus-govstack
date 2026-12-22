package federation

import "testing"

func TestConfigFromEnvKnowsWhenTheProviderIsItself(t *testing.T) {
	t.Setenv("SSO_ISSUER", "https://gerege.mn")
	t.Setenv("SSO_CLIENT_ISSUER", "https://gerege.mn/")
	t.Setenv("SSO_CLIENT_ID", "gerege-developer-console")
	t.Setenv("SSO_CLIENT_REDIRECT_URI", "https://developer.gerege.mn/api/v1/auth/sso/callback")
	if cfg := ConfigFromEnv(); !cfg.SelfIssued {
		t.Fatal("same origin as SSO_ISSUER should be self-issued")
	}
	t.Setenv("SSO_CLIENT_ISSUER", "https://accounts.example.mn")
	if cfg := ConfigFromEnv(); cfg.SelfIssued {
		t.Fatal("a foreign issuer is not self-issued")
	}
}
