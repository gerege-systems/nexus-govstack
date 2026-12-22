package security_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// A trusted-proxy list wider than a /24 or a /64 is said once at startup;
// a proxy's own address, loopback, and headers that are not believed are not.
func TestReportTrustedProxiesWarnsAboutWideRanges(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })

	for _, c := range []struct {
		name, trust, cidrs string
		wide               string
	}{
		{"the whole Docker space", "true", "172.16.0.0/12", "172.16.0.0/12"},
		{"one wide among narrow", "true", "172.18.0.1, 10.0.0.0/8", "10.0.0.0/8"},
		{"an IPv6 /48", "true", "2001:db8::/48", "2001:db8::/48"},
		{"the gateway alone", "true", "172.18.0.1", ""},
		{"a /24", "true", "172.18.0.0/24", ""},
		{"an IPv6 /64", "true", "2001:db8::/64", ""},
		{"loopback by default", "true", "", ""},
		{"headers not believed", "false", "172.16.0.0/12", ""},
	} {
		var out bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
		t.Setenv("TRUST_PROXY_HEADERS", c.trust)
		t.Setenv(security.TrustedProxyCIDRsEnv, c.cidrs)
		security.ReportTrustedProxies()
		logged := out.String()
		switch {
		case c.wide == "" && strings.Contains(logged, "wide range"):
			t.Errorf("%s: warned: %s", c.name, logged)
		case c.wide != "" && (!strings.Contains(logged, "wide range") || !strings.Contains(logged, c.wide)):
			t.Errorf("%s: want a warning naming %s, got %q", c.name, c.wide, logged)
		}
	}
}
