package security_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"golang.org/x/time/rate"
)

func TestHeadersMiddleware(t *testing.T) {
	handler := security.HeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("expected X-Content-Type-Options: nosniff")
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("expected X-Frame-Options: DENY")
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
		t.Errorf("Referrer-Policy is %q, want strict-origin-when-cross-origin", got)
	}
}

// The headers this middleware leaves out, and why each stays out: the legacy
// XSS filter switch is obsolete and harmful where it still works, and the two
// cross-origin isolation headers would cut a sign-in popup from its opener and
// blank the files other origins show (HeadersMiddleware's comment).
func TestHeadersMiddlewareLeavesOutTheHeadersThatWouldHarm(t *testing.T) {
	handler := security.HeadersMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, path := range []string{"/api/v1/units/list", "/oauth2/auth", "/r/units/"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		for _, header := range []string{"X-XSS-Protection", "Cross-Origin-Opener-Policy", "Cross-Origin-Resource-Policy"} {
			if got := rec.Header().Get(header); got != "" {
				t.Errorf("%s: %s is %q, want it absent", path, header, got)
			}
		}
	}
}

// Only a module's own pages may be framed, and only by this origin; an API
// response, a page with /r/ further down its path, and everything else stay
// unframeable.
func TestOnlyModulePagesMayBeFramedAndOnlyByThisOrigin(t *testing.T) {
	handler := security.HeadersMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for path, framed := range map[string]bool{
		"/r/units/":          true,
		"/r/me/units/list":   true,
		"/r/cp/units/":       true,
		"/api/v1/units/list": false,
		"/api/v1/r/units/":   false,
		"/r":                 false,
		"/apps/frame/units":  false,
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		xfo, csp := rec.Header().Get("X-Frame-Options"), rec.Header().Get("Content-Security-Policy")
		camera := strings.Contains(rec.Header().Get("Permissions-Policy"), "camera=(self)")
		if camera != framed {
			t.Errorf("%s: Permissions-Policy %q; camera of this origin only on module pages", path, rec.Header().Get("Permissions-Policy"))
		}
		if framed {
			if xfo != "SAMEORIGIN" || !strings.HasSuffix(csp, "; frame-ancestors 'self'") {
				t.Errorf("%s: X-Frame-Options %q, CSP %q; want SAMEORIGIN and frame-ancestors 'self'", path, xfo, csp)
			}
		} else if xfo != "DENY" || !strings.HasSuffix(csp, "; frame-ancestors 'none'") {
			t.Errorf("%s: X-Frame-Options %q, CSP %q; want DENY and frame-ancestors 'none'", path, xfo, csp)
		}
	}
}

// The script sources are pinned exactly: this origin, and WebAssembly
// compilation (a distribution's end-to-end encrypted chat runs a WebAssembly
// module in a Web Worker). 'wasm-unsafe-eval' admits no JavaScript eval;
// 'unsafe-eval', 'unsafe-inline' or another origin would be a different policy.
func TestScriptsComeFromThisOriginAndWebAssemblyMayCompile(t *testing.T) {
	handler := security.HeadersMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for _, path := range []string{"/", "/api/v1/units/list", "/r/units/"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		csp := rec.Header().Get("Content-Security-Policy")
		var script []string
		for _, directive := range strings.Split(csp, ";") {
			if fields := strings.Fields(directive); len(fields) > 0 && fields[0] == "script-src" {
				script = fields[1:]
			}
		}
		if got, want := strings.Join(script, " "), "'self' 'wasm-unsafe-eval'"; got != want {
			t.Errorf("%s: script-src is %q, want %q (CSP %q)", path, got, want, csp)
		}
		if !strings.HasPrefix(csp, "default-src 'self';") {
			t.Errorf("%s: CSP %q does not start from default-src 'self'", path, csp)
		}
	}
}

// An app's tab is a frame of another site: https, and plain http only to this
// machine and only outside production.
func TestThePageMayFrameAnAppsTab(t *testing.T) {
	for environment, want := range map[string]string{
		"production":  "; frame-src 'self' https:;",
		"development": "; frame-src 'self' https: http://localhost:* http://127.0.0.1:*;",
	} {
		t.Setenv("ENVIRONMENT", environment)
		rec := httptest.NewRecorder()
		security.HeadersMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).
			ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/apps/x", nil))
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, want) {
			t.Errorf("%s: CSP %q, want %q in it", environment, csp, want)
		}
	}
}

func TestIsValidSlug(t *testing.T) {
	if !security.IsValidSlug("contacts") {
		t.Errorf("expected 'contacts' to be valid slug")
	}
	if !security.IsValidSlug("io-example-inventory") {
		t.Errorf("expected 'io-example-inventory' to be valid slug")
	}
	if security.IsValidSlug("../../../etc/passwd") {
		t.Errorf("expected path traversal slug to fail validation")
	}
	if security.IsValidSlug("<script>") {
		t.Errorf("expected XSS injection slug to fail validation")
	}
}

func TestSafeCORSOrigins(t *testing.T) {
	tests := []struct {
		name  string
		env   string
		want  []string
		unset bool
	}{
		{name: "unset falls back to local development", unset: true,
			want: []string{"http://localhost:3000", "http://127.0.0.1:3000"}},
		{name: "single origin", env: "https://nexus.gov.mn",
			want: []string{"https://nexus.gov.mn"}},
		// The reason this function exists: a list written with spaces after the
		// commas used to yield origins with a leading space, which match no
		// Origin header a browser ever sends.
		{name: "spaces after the commas are not part of the origin",
			env:  "https://a.gov.mn, https://b.gov.mn ,\thttps://c.gov.mn",
			want: []string{"https://a.gov.mn", "https://b.gov.mn", "https://c.gov.mn"}},
		{name: "empty entries are dropped", env: "https://a.gov.mn,,https://b.gov.mn,",
			want: []string{"https://a.gov.mn", "https://b.gov.mn"}},
		{name: "a value of only separators falls back rather than allowing nothing",
			env:  " , ",
			want: []string{"http://localhost:3000", "http://127.0.0.1:3000"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unset {
				t.Setenv("ALLOWED_ORIGINS", "")
			} else {
				t.Setenv("ALLOWED_ORIGINS", tc.env)
			}
			got := security.SafeCORSOrigins()
			if len(got) != len(tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
			}
		})
	}
}

func TestSharedRateLimitMiddlewareWithoutAStore(t *testing.T) {
	limiter := security.NewIPRateLimiter(rate.Limit(2), 2) // 2 requests allowed
	middleware := security.SharedRateLimitMiddleware(limiter, nil)

	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("POST", "/auth/login", nil)
	req.RemoteAddr = "192.168.1.100:12345"

	// Request 1: OK
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec1.Code)
	}

	// Request 2: OK
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec2.Code)
	}

	// Request 3: 429 Too Many Requests
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests, got %d", rec3.Code)
	}
}

func TestClientIPUsesTrustedProxyBoundary(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	req.Header.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.7")
	req.Header.Set("X-Real-IP", "192.0.2.9")

	t.Setenv("TRUSTED_PROXY_CIDRS", "")
	t.Setenv("TRUST_PROXY_HEADERS", "")
	if got := security.ClientIP(req); got != "127.0.0.1" {
		t.Fatalf("untrusted headers: got %q", got)
	}
	t.Setenv("TRUST_PROXY_HEADERS", "true")
	if got := security.ClientIP(req); got != "203.0.113.7" {
		t.Fatalf("both headers: got %q, want the right-most XFF", got)
	}
	req.Header.Del("X-Forwarded-For")
	if got := security.ClientIP(req); got != "192.0.2.9" {
		t.Fatalf("X-Real-IP without XFF: got %q", got)
	}
}

// From a trusted peer the address is the X-Forwarded-For walk; X-Real-IP
// stands in only when no X-Forwarded-For came, and never decides past it.
func TestClientIPPrefersTheForwardedForWalkOverXRealIP(t *testing.T) {
	t.Setenv("TRUST_PROXY_HEADERS", "true")
	t.Setenv("TRUSTED_PROXY_CIDRS", "172.18.0.2, 10.0.0.5")

	for _, c := range []struct {
		name, peer, realIP string
		xff                []string
		want               string
	}{
		{"nothing forwarded", "172.18.0.2:1", "", nil, "172.18.0.2"},
		{"X-Real-IP alone", "172.18.0.2:1", "203.0.113.7", nil, "203.0.113.7"},
		{"X-Real-IP alone, not an address", "172.18.0.2:1", "nonsense", nil, "172.18.0.2"},
		{"XFF alone", "172.18.0.2:1", "", []string{"203.0.113.7"}, "203.0.113.7"},
		{"both, the caller's X-Real-IP passed through", "172.18.0.2:1", "198.51.100.9", []string{"203.0.113.7"}, "203.0.113.7"},
		{"both, the caller wrote the left of XFF", "172.18.0.2:1", "198.51.100.9", []string{"198.51.100.9, 203.0.113.7"}, "203.0.113.7"},
		{"both, a trusted hop on the right", "172.18.0.2:1", "198.51.100.9", []string{"203.0.113.7, 10.0.0.5"}, "203.0.113.7"},
		{"XFF in two lines, the proxy's last", "172.18.0.2:1", "", []string{"198.51.100.9", "203.0.113.7"}, "203.0.113.7"},
		{"XFF with nothing usable, X-Real-IP set", "172.18.0.2:1", "198.51.100.9", []string{"unknown"}, "172.18.0.2"},
		{"untrusted peer, both set", "203.0.113.50:1", "198.51.100.9", []string{"198.51.100.9"}, "203.0.113.50"},
		{"IPv6 client through XFF", "172.18.0.2:1", "198.51.100.9", []string{"2001:db8::1:2"}, "2001:db8::1:2"},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = c.peer
		if c.realIP != "" {
			req.Header.Set("X-Real-IP", c.realIP)
		}
		for _, line := range c.xff {
			req.Header.Add("X-Forwarded-For", line)
		}
		if got := security.ClientIP(req); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TRUST_PROXY_HEADERS=true used to hand the choice of address to anybody who
// could reach the socket. A peer outside TRUSTED_PROXY_CIDRS is its own address,
// whatever it sends.
func TestClientIPIgnoresHeadersFromAnUntrustedPeer(t *testing.T) {
	t.Setenv("TRUST_PROXY_HEADERS", "true")
	t.Setenv("TRUSTED_PROXY_CIDRS", "")

	for _, peer := range []string{"203.0.113.50:1234", "10.0.0.10:4321", "[2001:db8::1]:443"} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = peer
		req.Header.Set("X-Real-IP", "198.51.100.88")
		req.Header.Set("X-Forwarded-For", "198.51.100.88")
		host, _, _ := net.SplitHostPort(peer)
		if got := security.ClientIP(req); got != host {
			t.Errorf("peer %s spoofed its address as %q", peer, got)
		}
	}

	// IPv6 loopback is loopback.
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "[::1]:80"
	req.Header.Set("X-Real-IP", "192.0.2.9")
	if got := security.ClientIP(req); got != "192.0.2.9" {
		t.Errorf("::1 is a trusted proxy by default, got %q", got)
	}
}

// A proxy on a Docker bridge is named explicitly, and a chain of trusted hops
// is walked past to the first address that is not one of them.
func TestClientIPHonoursConfiguredProxiesAndSkipsTrustedHops(t *testing.T) {
	t.Setenv("TRUST_PROXY_HEADERS", "true")
	t.Setenv("TRUSTED_PROXY_CIDRS", "172.16.0.0/12, 10.0.0.5")

	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "172.18.0.1:5555"
	// The caller wrote the left-most value; 10.0.0.5 is a second trusted hop.
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.7, 10.0.0.5")
	if got := security.ClientIP(req); got != "203.0.113.7" {
		t.Fatalf("got %q, want the first untrusted hop from the right", got)
	}

	// Loopback is no longer trusted once the list is set to something else.
	req.RemoteAddr = "127.0.0.1:5555"
	if got := security.ClientIP(req); got != "127.0.0.1" {
		t.Fatalf("loopback outside the configured list was trusted: %q", got)
	}

	// A list of nothing but typos falls back to loopback, never to everybody.
	t.Setenv("TRUSTED_PROXY_CIDRS", "not-a-cidr")
	req.RemoteAddr = "203.0.113.50:1"
	if got := security.ClientIP(req); got != "203.0.113.50" {
		t.Fatalf("an unparseable list trusted a public peer: %q", got)
	}
}

// ENVIRONMENT is read one way everywhere: " Production " is production for
// HSTS as it is for the startup checks (config.IsProduction).
func TestHSTSFollowsTheTolerantProductionParse(t *testing.T) {
	t.Setenv("ENVIRONMENT", " Production ")
	handler := security.HeadersMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Error("ENVIRONMENT=\" Production \" passes the production checks but sends no HSTS")
	}
}
