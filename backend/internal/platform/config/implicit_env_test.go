package config

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// ENVIRONMENT fails closed: only a value somebody wrote on purpose relaxes
// anything. Unset, a typo, "prod" and "staging" are all production — for every
// consumer, because every consumer asks IsProduction.
func TestOnlyANamedNonProductionEnvironmentIsNotProduction(t *testing.T) {
	for _, tc := range []struct {
		environment string
		production  bool
	}{
		{"", true},
		{"   ", true},
		{"prod", true},
		{"staging", true},
		{"dev", true},
		{"development1", true},
		{"production", true},
		{"Production", true},
		{" production ", true},
		{"development", false},
		{" Development ", false},
		{"test", false},
		{"TEST", false},
	} {
		t.Setenv("ENVIRONMENT", tc.environment)
		if got := IsProduction(); got != tc.production {
			t.Errorf("ENVIRONMENT=%q: IsProduction() = %v, want %v", tc.environment, got, tc.production)
		}
	}
}

// An unrecognised value is not a reason to stay down: a distribution that set
// "prod" comes up, hardened, when its configuration is a production one. What
// it gets is production's validation — the same refusals, for the same reasons.
func TestAnUnrecognisedEnvironmentIsValidatedAsProduction(t *testing.T) {
	for _, name := range []string{"DATABASE_URL", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		t.Setenv(name, settingFor(name))
	}
	t.Setenv("EID_RP_UUID", "")
	t.Setenv("SSO_CLIENT_ISSUER", "")
	for _, flag := range identityMockFlags {
		t.Setenv(flag, "")
	}
	t.Setenv("SEED_DEMO_DATA", "")

	for _, environment := range []string{"", "prod", "staging", "Production", " production "} {
		t.Setenv("ENVIRONMENT", environment)

		t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
		if err := ValidateProduction(); err != nil {
			t.Errorf("ENVIRONMENT=%q with a production configuration was refused: %v", environment, err)
		}
		t.Setenv("PUBLIC_ORIGIN", "http://nexus.localhost:3000")
		if err := ValidateProduction(); err == nil {
			t.Errorf("ENVIRONMENT=%q started with a plain-HTTP PUBLIC_ORIGIN", environment)
		}
		t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
		t.Setenv("EID_MOCK_MODE", "true")
		if err := ValidateProduction(); err == nil {
			t.Errorf("ENVIRONMENT=%q started with EID_MOCK_MODE on", environment)
		}
		t.Setenv("EID_MOCK_MODE", "")
		// The demo account is refused without refusing to start.
		t.Setenv("SEED_DEMO_DATA", "true")
		if err := ValidateProduction(); err != nil {
			t.Errorf("ENVIRONMENT=%q with SEED_DEMO_DATA on was refused: %v", environment, err)
		}
		if SeedingEnabled() {
			t.Errorf("ENVIRONMENT=%q seeds the demo account", environment)
		}
		t.Setenv("SEED_DEMO_DATA", "")
	}

	// The two named non-production values are asked nothing.
	for _, environment := range []string{"development", "test"} {
		t.Setenv("ENVIRONMENT", environment)
		t.Setenv("PUBLIC_ORIGIN", "http://nexus.localhost:3000")
		t.Setenv("EID_MOCK_MODE", "true")
		t.Setenv("SEED_DEMO_DATA", "true")
		if err := ValidateProduction(); err != nil {
			t.Errorf("ENVIRONMENT=%q was held to production's rules: %v", environment, err)
		}
		t.Setenv("EID_MOCK_MODE", "")
		t.Setenv("SEED_DEMO_DATA", "")
	}
}

// Startup says so once, naming the value, when production's rules apply to a
// deployment that did not ask for them by name — and says nothing otherwise.
func TestStartupNamesAnUnrecognisedEnvironment(t *testing.T) {
	for _, tc := range []struct {
		environment string
		reported    bool
	}{
		{"", true},
		{"prod", true},
		{"staging", true},
		{"production", false},
		{" Production ", false},
		{"development", false},
		{"test", false},
	} {
		var logged bytes.Buffer
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
		t.Setenv("ENVIRONMENT", tc.environment)
		reportUnrecognisedEnvironment()
		slog.SetDefault(previous)

		if got := logged.Len() > 0; got != tc.reported {
			t.Errorf("ENVIRONMENT=%q: reported = %v, want %v (%s)", tc.environment, got, tc.reported, logged.String())
		}
		if tc.reported && tc.environment != "" && !strings.Contains(logged.String(), "value="+tc.environment) {
			t.Errorf("ENVIRONMENT=%q: the line does not name the value: %s", tc.environment, logged.String())
		}
		if tc.reported && !strings.Contains(logged.String(), "level=ERROR") {
			t.Errorf("ENVIRONMENT=%q: the line is not loud: %s", tc.environment, logged.String())
		}
	}
}

// Mocks and the demo account are opt-in everywhere: unset means off, whatever
// ENVIRONMENT says — including when it says nothing.
func TestMocksAndSeedingAreOptIn(t *testing.T) {
	for _, environment := range []string{"", "prod", "development", "test", "production"} {
		t.Setenv("ENVIRONMENT", environment)
		t.Setenv("EID_MOCK_MODE", "")
		t.Setenv("SEED_DEMO_DATA", "")
		if MockEnabled("EID_MOCK_MODE") {
			t.Errorf("ENVIRONMENT=%q: an unset mock flag enabled mock mode", environment)
		}
		if SeedingEnabled() {
			t.Errorf("ENVIRONMENT=%q: an unset SEED_DEMO_DATA seeded the demo account", environment)
		}
		relaxed := environment == "development" || environment == "test"
		for _, value := range []string{"true", "1", "YES"} {
			t.Setenv("EID_MOCK_MODE", value)
			t.Setenv("SEED_DEMO_DATA", value)
			// Production — named or not — refuses every mock and the demo
			// account, asked for or not.
			if MockEnabled("EID_MOCK_MODE") != relaxed {
				t.Errorf("ENVIRONMENT=%q: EID_MOCK_MODE=%q gave mock %v", environment, value, MockEnabled("EID_MOCK_MODE"))
			}
			if SeedingEnabled() != relaxed {
				t.Errorf("ENVIRONMENT=%q: SEED_DEMO_DATA=%q gave seeding %v", environment, value, SeedingEnabled())
			}
		}
		t.Setenv("EID_MOCK_MODE", "false")
		if MockEnabled("EID_MOCK_MODE") {
			t.Errorf("ENVIRONMENT=%q: false enabled mock mode", environment)
		}
	}
}
