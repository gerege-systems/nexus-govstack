// Package config centralises how the platform reads environment-driven
// runtime switches.
package config

import (
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// MockEnabled reports whether a national-integration connector (e-ID Mongolia)
// should serve canned identities instead of calling the live gateway.
//
// The first rule was `os.Getenv(name) != "false"`, i.e. mock mode was ON by
// default. In production that turns the E-ID login endpoint into an
// unauthenticated door: any registration number returns a "verified" citizen.
// The second rule kept that default outside production, which only moved the
// door: "outside production" included a deployment whose ENVIRONMENT was never
// set, and forgetting one variable is exactly the mistake a default has to
// survive. So mock mode is now never implicit anywhere — it is on only when
// the flag says so. docker-compose.yml and .env.example ask for it for local
// development.
//
// In production no mock runs at all, flag or not: a mock signs and signs in
// citizens who never touched their phone, and a flag left on by a copied
// .env is all it would take. The flag is refused, loudly, and the live
// gateway is used.
func MockEnabled(name string) bool {
	if !EnvBool(name, false) {
		return false
	}
	if IsProduction() {
		slog.Error("mock integration mode refused in production; the live gateway is used", "flag", name)
		return false
	}
	return true
}

// EnvBool reads a yes/no switch from the environment. Only the answer that
// departs from def counts: with def false, "true", "1" or "yes" turns it on;
// with def true, "false", "0", "no" or "off" turns it off. Anything else — a
// typo included — is def, so a mistyped value never flips a switch away from
// where its default leaves it.
func EnvBool(name string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "true", "1", "yes":
		return true
	case "false", "0", "no", "off":
		return false
	}
	return def
}

// productionEnvironment is the value a production deployment names itself by.
// Everything nonProductionEnvironments does not list is read as this one.
const productionEnvironment = "production"

// nonProductionEnvironments are the only values of ENVIRONMENT that relax
// anything: a developer's machine (docker-compose.yml, .env.example, the
// makefile) and a test run (CI). The list is closed on purpose — see
// IsProduction.
var nonProductionEnvironments = []string{"development", "test"}

// environment is ENVIRONMENT as it is compared: surrounding space and case
// ignored, so " Production " and "production" are one value.
func environment() string {
	return strings.ToLower(strings.TrimSpace(os.Getenv("ENVIRONMENT")))
}

// IsProduction reports whether this process must behave as a production
// deployment. It does unless ENVIRONMENT names one of
// nonProductionEnvironments.
//
// The rule used to be the other way round — production only when ENVIRONMENT
// said exactly that — and every relaxation hangs on this one answer: cookies
// without Secure, no HSTS, the e-ID mocks, TOTP secrets and the OIDC signing key stored unsealed,
// loopback redirect hosts. So "prod", "staging", a typo, or a variable that was
// never set quietly switched all of it off on a server somebody believed was
// hardened. A default has to survive the forgotten line: an unset or
// unrecognised value is production, and only a value somebody wrote on purpose
// relaxes anything.
//
// It is the one reading: the startup checks, HSTS, every Secure cookie and
// every other consumer ask here, so no value can pass one and miss the others.
func IsProduction() bool {
	return !slices.Contains(nonProductionEnvironments, environment())
}

// SupportedLocales and LocaleFromRequest moved to pkg/nexus.
//
// They had to: a module cannot import internal/platform/config, and a module
// that renders a menu label or a report title per locale has no other way to
// learn which locale was asked for. internal/apps/reports imported this package
// for exactly one function, which was the last reason it imported the platform
// at all.
//
// Kept as aliases so the platform's own callers did not all have to change in
// the same commit.
var SupportedLocales = nexus.SupportedLocales

// LocaleFromRequest is the language this caller asked for. See
// nexus.LocaleFromRequest.
func LocaleFromRequest(r *http.Request) string { return nexus.LocaleFromRequest(r) }

// SeedingEnabled reports whether the documented demo account should be created.
//
// It lives here rather than beside the seeder because two packages need the
// same answer: the seeder, which acts on it, and the platform, which warns when
// it disagrees with the access mode — a seeder that creates accounts on a
// platform configured to create no accounts is somebody's intent getting lost
// between two files.
//
// The account has a published password, so it is never seeded unless somebody
// asks for it in so many words — for the same reason as MockEnabled: a
// deployment that forgot ENVIRONMENT must not come up with a known login.
//
// In production it is never seeded at all, flag or not: a flag left on by a
// copied .env is all it would take. This is the one reading of the flag, so no
// caller can seed there; ValidateProduction says so once at startup
// (reportRefusedDemoSeeding) and the deployment starts without the account.
func SeedingEnabled() bool { return EnvBool("SEED_DEMO_DATA", false) && !IsProduction() }

// DemoEmail is the account the demo seeder creates and the development sign-in
// opens.
const DemoEmail = "admin@example.com"

// DevLoginEnabled reports whether the sign-in card offers one click as the demo
// account. Two things have to hold: the demo account is seeded, which
// production never does, and the platform's own address is this machine's, so
// that a server on a network started with ENVIRONMENT=development stays closed.
func DevLoginEnabled() bool {
	origin, err := url.Parse(WebOrigin())
	if err != nil || !SeedingEnabled() {
		return false
	}
	host := origin.Hostname()
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}
