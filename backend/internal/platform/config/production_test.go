package config

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	eidrp "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

func TestValidateProduction(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	for _, name := range []string{"DATABASE_URL", "PUBLIC_ORIGIN", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	t.Setenv("PUBLIC_ORIGIN", "http://nexus.example")
	if err := ValidateProduction(); err == nil {
		t.Fatal("expected insecure origin rejection")
	}
}

// A production deployment with an e-ID relying party refuses to start unless
// the CA's signature is enforced, or warn is kept on purpose.
func TestValidateProductionRequiresEnforcedEIDVerification(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	for _, name := range []string{"DATABASE_URL", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	t.Setenv("EID_VERIFY_RESPONSE_ALLOW_WARN", "")

	t.Setenv("EID_RP_UUID", "")
	t.Setenv("EID_VERIFY_RESPONSE", "")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("a deployment without e-ID was refused: %v", err)
	}

	t.Setenv("EID_RP_UUID", "00000000-0000-0000-0000-000000000001")
	for _, mode := range []string{"", "warn", "off", "enfroce"} {
		t.Setenv("EID_VERIFY_RESPONSE", mode)
		if err := ValidateProduction(); err == nil {
			t.Fatalf("EID_VERIFY_RESPONSE=%q started in production", mode)
		}
	}
	t.Setenv("EID_VERIFY_RESPONSE", "enforce")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("enforce was refused: %v", err)
	}

	t.Setenv("EID_VERIFY_RESPONSE_ALLOW_WARN", "true")
	t.Setenv("EID_VERIFY_RESPONSE", "warn")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("warn with the explicit override was refused: %v", err)
	}
	t.Setenv("EID_VERIFY_RESPONSE", "off")
	if err := ValidateProduction(); err == nil {
		t.Fatal("off started in production; the override covers warn only")
	}

	t.Setenv("ENVIRONMENT", "development")
	t.Setenv("EID_VERIFY_RESPONSE_ALLOW_WARN", "")
	t.Setenv("EID_VERIFY_RESPONSE", "")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("development keeps the warn default: %v", err)
	}
}

func TestValidateProductionRefusesIdentityMocks(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	for _, name := range []string{"DATABASE_URL", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	for _, flag := range identityMockFlags {
		t.Run(flag, func(t *testing.T) {
			t.Setenv(flag, "true")
			if err := ValidateProduction(); err == nil {
				t.Fatalf("%s=true in production must refuse to boot", flag)
			}
			t.Setenv(flag, "false")
			if err := ValidateProduction(); err != nil {
				t.Fatalf("%s=false must be accepted: %v", flag, err)
			}
		})
	}
	// Outside production the same switch is the local development default.
	t.Setenv("ENVIRONMENT", "development")
	t.Setenv("EID_MOCK_MODE", "true")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("development must accept mock mode: %v", err)
	}
}

// The demo account has a published password and is made administrator and
// founder. A production deployment that asks for it still starts — refusing
// would turn a line left in a copied .env into an outage — but the account is
// not created, and startup says so once, at ERROR.
func TestProductionStartsWithoutTheDemoAccountItAskedFor(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	for _, name := range []string{"DATABASE_URL", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")

	validate := func() (string, error) {
		var logged bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
		defer slog.SetDefault(previous)
		err := ValidateProduction()
		return logged.String(), err
	}

	for _, value := range []string{"true", "1", "YES"} {
		t.Setenv("SEED_DEMO_DATA", value)
		logged, err := validate()
		if err != nil {
			t.Errorf("SEED_DEMO_DATA=%q in production must not refuse to boot: %v", value, err)
		}
		if !strings.Contains(logged, "level=ERROR") || !strings.Contains(logged, "SEED_DEMO_DATA refused in production") {
			t.Errorf("SEED_DEMO_DATA=%q in production: the refusal is not logged at ERROR: %s", value, logged)
		}
		if SeedingEnabled() {
			t.Errorf("SEED_DEMO_DATA=%q seeds the demo account in production", value)
		}
	}
	// Off, unset, or an unrecognised value (EnvBool reads it as the default, off):
	// nothing was asked for, so nothing is said.
	for _, value := range []string{"false", "", "enabled"} {
		t.Setenv("SEED_DEMO_DATA", value)
		logged, err := validate()
		if err != nil {
			t.Errorf("SEED_DEMO_DATA=%q must be accepted in production: %v", value, err)
		}
		if strings.Contains(logged, "SEED_DEMO_DATA") {
			t.Errorf("SEED_DEMO_DATA=%q in production reported a refusal: %s", value, logged)
		}
		if SeedingEnabled() {
			t.Errorf("SEED_DEMO_DATA=%q seeds the demo account", value)
		}
	}
}

// The seed decision itself: on only when the flag asks for it and the
// environment is a named non-production one.
func TestTheDemoAccountIsSeededOnlyOutsideProduction(t *testing.T) {
	for _, tc := range []struct {
		environment, flag string
		seeded            bool
	}{
		{"development", "true", true},
		{"test", "true", true},
		{"development", "false", false},
		{"development", "", false},
		{"production", "true", false},
		{"prod", "true", false},
		{"staging", "true", false},
		{"", "true", false},
		{"production", "", false},
	} {
		t.Setenv("ENVIRONMENT", tc.environment)
		t.Setenv("SEED_DEMO_DATA", tc.flag)
		if got := SeedingEnabled(); got != tc.seeded {
			t.Errorf("ENVIRONMENT=%q SEED_DEMO_DATA=%q: SeedingEnabled() = %v, want %v", tc.environment, tc.flag, got, tc.seeded)
		}
	}
	// Outside production the flag is asked nothing at startup either.
	t.Setenv("ENVIRONMENT", "development")
	t.Setenv("SEED_DEMO_DATA", "true")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("development must accept the demo account: %v", err)
	}
}

// A production deployment with an e-ID relying party refuses to start when the
// trust store cannot be built: nothing e-ID answers could be verified.
func TestValidateProductionRequiresABuildableEIDTrustStore(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	for _, name := range []string{"DATABASE_URL", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	t.Setenv("EID_VERIFY_RESPONSE", "enforce")
	t.Setenv("EID_RP_UUID", "00000000-0000-0000-0000-000000000001")

	if err := ValidateProduction(); err != nil {
		t.Fatalf("the embedded trust store was refused: %v", err)
	}

	eidTrustStore = func() (*eidrp.TrustStore, error) { return nil, errors.New("no anchor") }
	t.Cleanup(func() { eidTrustStore = eidrp.DefaultTrustStore })
	if err := ValidateProduction(); err == nil {
		t.Fatal("production started with no e-ID trust store")
	}

	t.Setenv("EID_RP_UUID", "")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("a deployment without e-ID was refused over its trust store: %v", err)
	}

	t.Setenv("EID_RP_UUID", "00000000-0000-0000-0000-000000000001")
	t.Setenv("ENVIRONMENT", "development")
	if err := ValidateProduction(); err != nil {
		t.Fatalf("development was refused over its trust store: %v", err)
	}
}

// The signing ceremony's mocks are refused like the sign-in ones:
// EID_SIGN_MOCK_MODE completes a PIN2 signature nobody gave, and
// ESIGN_MOCK_MODE stores an unsigned PDF as signed.
func TestValidateProductionRefusesSigningMocks(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	for _, name := range []string{"DATABASE_URL", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	for _, flag := range []string{"EID_SIGN_MOCK_MODE", "ESIGN_MOCK_MODE"} {
		t.Setenv(flag, "true")
		if err := ValidateProduction(); err == nil {
			t.Errorf("%s=true in production must refuse to boot", flag)
		}
		t.Setenv(flag, "")
	}
}

// The env anchors and the citizen-issuer list are checked too: production does
// not start with an EID_ROOT_CA_* or EID_CITIZEN_ISSUER_SKIS that sign-in would
// only log and skip.
func TestValidateProductionRefusesUnusableEIDTrustSettings(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	for _, name := range []string{"DATABASE_URL", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	t.Setenv("EID_VERIFY_RESPONSE", "enforce")
	t.Setenv("EID_RP_UUID", "00000000-0000-0000-0000-000000000001")

	for name, value := range map[string]string{
		"EID_ROOT_CA_PEM":         "not a certificate",
		"EID_ROOT_CA_FILE":        "/nonexistent/eid-root.pem",
		"EID_CITIZEN_ISSUER_SKIS": "not-hex",
	} {
		t.Setenv(name, value)
		if err := ValidateProduction(); err == nil {
			t.Errorf("%s=%q started in production", name, value)
		}
		t.Setenv(name, "")
	}
}

// settingFor is a value a required setting accepts: any for most, an https
// origin for the origins list (validateAllowedOrigins).
func settingFor(name string) string {
	if name == "ALLOWED_ORIGINS" {
		return "https://app.example.mn, https://admin.example.mn"
	}
	return "set"
}

func TestAllowedOriginsMustBeHTTPSOrigins(t *testing.T) {
	for _, bad := range []string{"null", "*", "http://app.example.mn", "https://*.example.mn", "https://app.example.mn/path", "https://u@app.example.mn"} {
		if validateAllowedOrigins("https://ok.example.mn, "+bad) == nil {
			t.Errorf("%q was accepted as an allowed origin", bad)
		}
	}
	if err := validateAllowedOrigins("https://app.example.mn, https://app.example.mn:8443/"); err != nil {
		t.Errorf("https origins were refused: %v", err)
	}
}
