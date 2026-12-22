package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"

	eidrp "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

// ValidateProduction rejects dangerous implicit development defaults before
// the server opens a listener.
//
// It applies to every deployment IsProduction answers for — one that names
// itself production, and one that names nothing or something unrecognised.
func ValidateProduction() error {
	reportUnrecognisedEnvironment()
	if !IsProduction() {
		return nil
	}
	reportRefusedDemoSeeding()
	for _, name := range []string{"DATABASE_URL", "PUBLIC_ORIGIN", "ALLOWED_ORIGINS", "SSO_DEFAULT_CLIENT_SECRET"} {
		if strings.TrimSpace(os.Getenv(name)) == "" {
			return fmt.Errorf("%s is required in production", name)
		}
	}
	origin, err := url.Parse(os.Getenv("PUBLIC_ORIGIN"))
	if err != nil || origin.Scheme != "https" || origin.Host == "" || origin.User != nil {
		return fmt.Errorf("PUBLIC_ORIGIN must be an absolute HTTPS origin")
	}
	if origin.Path != "" && origin.Path != "/" {
		return fmt.Errorf("PUBLIC_ORIGIN must not contain a path")
	}
	if err := validateAllowedOrigins(os.Getenv("ALLOWED_ORIGINS")); err != nil {
		return err
	}
	if err := refuseIdentityMocks(); err != nil {
		return err
	}
	if err := validateEIDVerification(); err != nil {
		return err
	}
	if err := validateEIDTrustStore(); err != nil {
		return err
	}
	if err := validateEIDClientCert(); err != nil {
		return err
	}
	return validateSSOClient()
}

// reportUnrecognisedEnvironment says, once at startup and loudly, that this
// deployment is being held to production's rules without having asked for them.
//
// An unset ENVIRONMENT, "prod", "staging" or a typo is production to
// IsProduction — it comes up hardened rather than not at all, because a
// distribution that wrote "prod" meant exactly that. But the checks that follow
// then refuse what production refuses (a plain-HTTP PUBLIC_ORIGIN, a mock),
// and "is required in production" explains nothing to somebody
// who never wrote the word. This line names the value they did write.
//
// It replaces the check that refused to start an unset ENVIRONMENT behind an
// HTTPS PUBLIC_ORIGIN: that guessed at production from one signal and let
// every other spelling through; now there is nothing left to guess.
func reportUnrecognisedEnvironment() {
	if name := environment(); name == productionEnvironment || !IsProduction() {
		return
	}
	slog.Error("ENVIRONMENT is unset or not a recognised value; this deployment is treated as production",
		"value", os.Getenv("ENVIRONMENT"),
		"recognised", strings.Join(append([]string{productionEnvironment}, nonProductionEnvironments...), ", "),
		"remedy", "set ENVIRONMENT=production; only "+strings.Join(nonProductionEnvironments, " or ")+
			" relaxes cookies, HSTS, mocks and key sealing")
}

// validateEIDVerification refuses to start a production deployment that
// signs citizens in with e-ID but does not enforce the check of the CA's
// signature (platform/eid/rp/verify.go).
//
// Unset EID_VERIFY_RESPONSE means warn, the rollout default: an approval that
// does not verify is logged and admitted. In production that is an identity
// taken on the word of whoever answers at the CA's address, and it used to be
// silent. A deployment still collecting evidence that its CA verifies may keep
// warn with EID_VERIFY_RESPONSE_ALLOW_WARN=true, which is logged at ERROR on
// every start so that nobody forgets it is on. "off" has no escape hatch.
//
// A deployment with no relying party (EID_RP_UUID empty) has no e-ID sign-in
// to verify and is not asked.
func validateEIDVerification() error {
	if strings.TrimSpace(os.Getenv("EID_RP_UUID")) == "" {
		return nil
	}
	return EIDVerificationAllowed()
}

// EIDVerificationAllowed is the same rule asked at run time, by a relying
// party an administrator configured after boot (/admin): nil outside production, and in
// production only for enforce (or warn with the explicit override).
func EIDVerificationAllowed() error {
	if !IsProduction() {
		return nil
	}
	raw := os.Getenv("EID_VERIFY_RESPONSE")
	mode, known := eidrp.ParseVerifyMode(raw)
	switch {
	case known && mode == eidrp.VerifyEnforce:
		return nil
	case known && mode == eidrp.VerifyWarn && EnvBool("EID_VERIFY_RESPONSE_ALLOW_WARN", false):
		slog.Error("EID_VERIFY_RESPONSE is not enforce in production: an e-ID approval whose signature does not verify is admitted",
			"mode", string(mode), "override", "EID_VERIFY_RESPONSE_ALLOW_WARN=true",
			"remedy", "set EID_VERIFY_RESPONSE=enforce once the logs show no 'approved session did not verify'")
		return nil
	}
	return fmt.Errorf("EID_VERIFY_RESPONSE must be enforce in production (got %q): an e-ID approval would be admitted without its signature being checked; "+
		"set EID_VERIFY_RESPONSE=enforce, or EID_VERIFY_RESPONSE=warn with EID_VERIFY_RESPONSE_ALLOW_WARN=true while verification is still being proved", raw)
}

// eidTrustStore builds the chain sign-in and signing verify against; a
// variable so a test can make it fail.
var eidTrustStore = eidrp.DefaultTrustStore

// validateEIDTrustStore refuses to start a production deployment with an e-ID
// relying party when the trust store cannot be built. Sign-in would otherwise
// fall back to verification off ("running unverified") and every signature
// would fail its check after the citizen had entered PIN2 — both found out
// from logs, after the fact. EID_ROOT_CA_* and EID_CITIZEN_ISSUER_SKIS only
// add to or narrow this store; without it there is nothing to verify against.
func validateEIDTrustStore() error {
	if strings.TrimSpace(os.Getenv("EID_RP_UUID")) == "" {
		return nil
	}
	if _, err := eidTrustStore(); err != nil {
		return fmt.Errorf("the e-ID trust store cannot be built, so e-ID responses and signatures could not be verified: %w", err)
	}
	// What the env adds is checked too: outside production an unusable anchor
	// or issuer list is logged and skipped, which here would be sign-ins and
	// signatures failing against a CA somebody meant to trust.
	if err := eidTrustEnvError(); err != nil {
		return fmt.Errorf("the e-ID trust settings cannot be used: %w", err)
	}
	return nil
}

// identityMockFlags are the mock switches that mint a citizen, or a citizen's
// signature, out of nothing. MockEnabled only warned about them in production,
// and a warning is a line somebody reads after the fact: with one of these on,
// any registration number signs in as a "verified" person, or a document is
// stored as SIGNED with no signature in it (ESIGN_MOCK_MODE hands the PDF back
// unchanged; EID_SIGN_MOCK_MODE completes a PIN2 ceremony nobody approved).
// Production refuses to start instead.
var identityMockFlags = []string{"EID_MOCK_MODE", "ESIGN_MOCK_MODE", "EID_SIGN_MOCK_MODE"}

func refuseIdentityMocks() error {
	for _, name := range identityMockFlags {
		if !EnvBool(name, false) {
			continue
		}
		switch name {
		case "ESIGN_MOCK_MODE", "EID_SIGN_MOCK_MODE":
			return fmt.Errorf("%s must not be enabled in production: it stores unsigned documents as signed", name)
		}
		return fmt.Errorf("%s must not be enabled in production: it signs in any registration number as a verified citizen", name)
	}
	return nil
}

// reportRefusedDemoSeeding says, once at startup and loudly, that a production
// deployment asked for the demo account and is not getting it.
//
// The seeder creates admin@example.com with the password this repository
// documents and makes it administrator and founder of the demo workspaces.
// Opt-in was the only guard, and .env.example shipped the flag on: a production
// .env copied from it came up with a known login. SeedingEnabled is what keeps
// the account from being created; this is the line that tells the operator the
// flag they left on did nothing. It is not a reason to stay down — as with
// MockEnabled, the flag is refused and the deployment starts without it.
func reportRefusedDemoSeeding() {
	if !EnvBool("SEED_DEMO_DATA", false) {
		return
	}
	slog.Error("SEED_DEMO_DATA refused in production; the demo account is not created",
		"flag", "SEED_DEMO_DATA",
		"remedy", "remove SEED_DEMO_DATA from this deployment's environment, or set it to false")
}

// validateSSOClient rejects a half-written relying-party configuration.
//
// The full check lives with the package that acts on it (ssoclient.Config's own
// Validate, which every deployment runs at startup). What is here is the part
// that is only a mistake *in production*: a plain-HTTP provider is allowed on
// the loopback interface so a developer can run two instances against each
// other, and that same allowance in production would be an identity handed
// across an unprotected hop.
func validateSSOClient() error {
	issuer := strings.TrimSpace(os.Getenv("SSO_CLIENT_ISSUER"))
	if issuer == "" {
		return nil
	}
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return fmt.Errorf("SSO_CLIENT_ISSUER must be an absolute HTTPS origin in production")
	}
	if strings.TrimSpace(os.Getenv("SSO_CLIENT_ID")) == "" {
		return fmt.Errorf("SSO_CLIENT_ID is required when SSO_CLIENT_ISSUER is set")
	}
	return nil
}

// validateAllowedOrigins refuses an ALLOWED_ORIGINS entry that is not an
// https origin: the list is trusted with credentials (CORS) and for CSRF, so
// "null" (any sandboxed frame), "*" or plain http would hand that trust out.
func validateAllowedOrigins(list string) error {
	for _, raw := range strings.Split(list, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" || strings.Contains(u.Host, "*") ||
			u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("ALLOWED_ORIGINS entry %q must be an https origin (https://host[:port])", raw)
		}
	}
	return nil
}
