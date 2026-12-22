package security_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"golang.org/x/time/rate"
)

// An IPv4 address is one budget; an IPv6 address shares its budget with the
// /64 it sits in; an IPv4 address written as IPv6 is the IPv4 address.
func TestRateLimitKey(t *testing.T) {
	for _, tc := range []struct {
		name, addr, want string
	}{
		{"ipv4 is its own key", "203.0.113.7", "203.0.113.7"},
		{"ipv4 with spaces", " 203.0.113.7 ", "203.0.113.7"},
		{"ipv4 neighbours stay apart", "203.0.113.8", "203.0.113.8"},
		{"ipv6 is its /64", "2001:db8:1:2:3:4:5:6", "2001:db8:1:2::/64"},
		{"ipv6 same /64, other host", "2001:db8:1:2::1", "2001:db8:1:2::/64"},
		{"ipv6 next /64", "2001:db8:1:3::1", "2001:db8:1:3::/64"},
		{"ipv6 written in upper case", "2001:DB8:1:2::A", "2001:db8:1:2::/64"},
		{"ipv6 loopback", "::1", "::/64"},
		{"ipv6 with a zone", "fe80::1%eth0", "fe80::/64"},
		{"ipv4-mapped ipv6 is the ipv4 address", "::ffff:203.0.113.7", "203.0.113.7"},
		{"ipv4-mapped, hex form", "::ffff:cb00:7107", "203.0.113.7"},
		{"not an address is left alone", "not-an-address", "not-an-address"},
		{"empty is left alone", "", ""},
	} {
		if got := security.RateLimitKey(tc.addr); got != tc.want {
			t.Errorf("%s: RateLimitKey(%q) = %q, want %q", tc.name, tc.addr, got, tc.want)
		}
	}
}

// The middleware draws from the key, not the address: two hosts of one IPv6
// /64 spend one budget, a host of the next /64 has its own, and two IPv4
// neighbours never share.
func TestRateLimitMiddlewareCountsAnIPv6NetworkAsOneCaller(t *testing.T) {
	t.Setenv("TRUST_PROXY_HEADERS", "")
	handler := security.SharedRateLimitMiddleware(security.NewIPRateLimiter(rate.Limit(0.001), 2), nil)(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	status := func(remoteAddr string) int {
		req := httptest.NewRequest(http.MethodPost, "/auth/login", nil)
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	if got := status("[2001:db8:1:2::1]:4000"); got != http.StatusOK {
		t.Fatalf("first request of the /64: %d", got)
	}
	if got := status("[2001:db8:1:2::2]:4000"); got != http.StatusOK {
		t.Fatalf("second request of the /64: %d", got)
	}
	if got := status("[2001:db8:1:2:ffff::3]:4000"); got != http.StatusTooManyRequests {
		t.Errorf("a third host of the same /64 answered %d, want 429", got)
	}
	if got := status("[2001:db8:1:3::1]:4000"); got != http.StatusOK {
		t.Errorf("a host of another /64 answered %d, want 200", got)
	}

	for _, addr := range []string{"198.51.100.1:4000", "198.51.100.1:4001"} {
		if got := status(addr); got != http.StatusOK {
			t.Fatalf("%s: %d", addr, got)
		}
	}
	if got := status("198.51.100.1:4002"); got != http.StatusTooManyRequests {
		t.Errorf("an IPv4 address past its budget answered %d, want 429", got)
	}
	if got := status("198.51.100.2:4000"); got != http.StatusOK {
		t.Errorf("the IPv4 neighbour answered %d, want 200", got)
	}
	// The IPv4 address written as IPv6 is the same caller, already refused.
	if got := status("[::ffff:198.51.100.1]:4000"); got != http.StatusTooManyRequests {
		t.Errorf("the IPv4-mapped form of a refused address answered %d, want 429", got)
	}
}
