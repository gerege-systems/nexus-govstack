package config

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// EIDProvider is the identity service a deployment signs citizens in through.
//
// Today there is one: e-ID Mongolia at rp.eidmongolia.mn (its CA answers at
// ca.eidmongolia.mn — certificates, not relying-party calls), speaking the e-ID
// Mongolia v3 relying-party protocol. The CA, the app a citizen approves in and
// the name they recognise travel together, so the choice stays a single
// variable, EID_PROVIDER, rather than a base URL and a name that could be set
// to disagree. (Gerege ID at ca.gerege.mn was the other until 2026-09-25, when
// that test CA was shut down; "gerege" is now an unknown value like any other.)
//
// EID_PROVIDER is read by the browser app as well (frontends/modern/src/shared/eid-provider.ts)
// — the two are halves of one setting, like BRAND_NAME: a deployment that
// switches only one of them sends the citizen to one CA while telling them to
// open the other's app.
type EIDProvider struct {
	// ID is the value EID_PROVIDER takes.
	ID string
	// Name is what a citizen reads: in a message, on a status screen.
	Name string
	// BaseURL is the relying-party API. No version segment: e-ID Mongolia has
	// one API, and a path prefix belongs in EID_BASE_URL if a server mounts
	// it under one. rp.eidmongolia.mn answers at its root; since 2026-09-29
	// it 404s under /v3, so a base ending in /v3 breaks every e-ID call.
	BaseURL string
}

// DefaultEIDProvider is what an unset or unknown EID_PROVIDER means.
const DefaultEIDProvider = "eidmongolia"

var eidProviders = map[string]EIDProvider{
	"eidmongolia": {ID: "eidmongolia", Name: "e-ID Mongolia", BaseURL: "https://rp.eidmongolia.mn"},
}

var warnUnknownEID sync.Once

// EID is the provider this deployment is configured for.
//
// The spelling is forgiving — "eid-mongolia" and "eID_Mongolia" mean what they
// obviously mean — because the value is typed by hand into a secret. A value
// that is none of them (the retired "gerege" included) falls back to the
// default with one warning rather than refusing to boot: a sign-in screen
// naming the wrong CA is a visible, fixable mistake, and a platform that will
// not start is not.
func EID() EIDProvider {
	raw := os.Getenv("EID_PROVIDER")
	id := normalizeEIDProvider(raw)
	if id == "" {
		return eidProviders[DefaultEIDProvider]
	}
	if provider, ok := eidProviders[id]; ok {
		return provider
	}
	warnUnknownEID.Do(func() {
		slog.Warn("unknown EID_PROVIDER; using the default",
			"value", raw, "default", DefaultEIDProvider, "known", "eidmongolia")
	})
	return eidProviders[DefaultEIDProvider]
}

// EIDBaseURL is where the relying-party API is reached. EID_BASE_URL still
// wins when set — a staging CA, a proxy in front of the real one — and the
// provider's own address is what an unset one means.
func EIDBaseURL() string {
	if base := strings.TrimSpace(os.Getenv("EID_BASE_URL")); base != "" {
		return base
	}
	return EID().BaseURL
}

func normalizeEIDProvider(value string) string {
	id := strings.ToLower(strings.TrimSpace(value))
	return strings.NewReplacer("-", "", "_", "", " ", "", ".", "").Replace(id)
}

// EIDRPName is the relying-party name the citizen's e-ID app shows when this
// deployment asks for a sign-in or a signature: EID_RP_NAME, else the brand
// name. One reading for both e-ID clients, so the phone does not name the
// platform one way at sign-in and another when signing.
func EIDRPName() string {
	if name := strings.TrimSpace(os.Getenv("EID_RP_NAME")); name != "" {
		return name
	}
	return BrandName()
}

// EIDClientCertFiles and EIDTransport live in pkg/nexus, where a module can
// reach them; these delegate, so there is one certificate and not two.
func EIDClientCertFiles() (certFile, keyFile string) { return nexus.EIDClientCertFiles() }

// EIDTransport — see nexus.EIDTransport.
func EIDTransport() http.RoundTripper { return nexus.EIDTransport() }

// validateEIDClientCert refuses a half-set or unreadable client certificate
// at boot, where the operator is looking, rather than at a citizen's sign-in.
func validateEIDClientCert() error {
	certFile, keyFile := EIDClientCertFiles()
	if certFile == "" && keyFile == "" {
		return nil
	}
	if certFile == "" || keyFile == "" {
		return fmt.Errorf("EID_CLIENT_CERT_FILE and EID_CLIENT_KEY_FILE must be set together")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("EID_CLIENT_CERT_FILE/EID_CLIENT_KEY_FILE: %w", err)
	}
	now := time.Now()
	if now.After(pair.Leaf.NotAfter) {
		return fmt.Errorf("EID_CLIENT_CERT_FILE expired on %s", pair.Leaf.NotAfter.Format(time.DateOnly))
	}
	if now.Before(pair.Leaf.NotBefore) {
		return fmt.Errorf("EID_CLIENT_CERT_FILE is not valid until %s", pair.Leaf.NotBefore.Format(time.RFC3339))
	}
	return nil
}
