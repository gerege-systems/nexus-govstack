package security

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/async"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"golang.org/x/time/rate"
)

type IPRateLimiter struct {
	mu       sync.Mutex
	visitors map[string]*visitor
	rate     rate.Limit
	burst    int
}

type visitor struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

func NewIPRateLimiter(r rate.Limit, b int) *IPRateLimiter {
	limiter := &IPRateLimiter{
		visitors: make(map[string]*visitor),
		rate:     r,
		burst:    b,
	}
	async.Daemon("rate-limiter-cleanup", limiter.cleanupVisitors)
	return limiter
}

func (i *IPRateLimiter) GetLimiter(ip string) *rate.Limiter {
	i.mu.Lock()
	defer i.mu.Unlock()

	v, exists := i.visitors[ip]
	if !exists {
		limiter := rate.NewLimiter(i.rate, i.burst)
		i.visitors[ip] = &visitor{limiter, time.Now()}
		return limiter
	}

	v.lastSeen = time.Now()
	return v.limiter
}

func (i *IPRateLimiter) cleanupVisitors() {
	for {
		time.Sleep(3 * time.Minute)
		i.mu.Lock()
		for ip, v := range i.visitors {
			if time.Since(v.lastSeen) > 5*time.Minute {
				delete(i.visitors, ip)
			}
		}
		i.mu.Unlock()
	}
}

// rateLimitV6Bits is how much of an IPv6 address names one subscriber: a /64
// is the smallest network an operator hands out, and every address inside it
// is the holder's to choose.
const rateLimitV6Bits = 64

// RateLimitKey names the budget a client address draws from. An IPv4 address is
// its own budget; an IPv6 address shares one with the rest of its /64, so a
// caller cannot find a fresh budget by moving inside the network it was given.
// An IPv4-mapped IPv6 address is the IPv4 address it carries. Anything that is
// not an address is returned as it came, so a caller that is refused today is
// refused under the same key tomorrow.
//
// It is for limiter keys only: audit rows keep the exact address ClientIP
// returns.
func RateLimitKey(addr string) string {
	parsed, err := netip.ParseAddr(strings.TrimSpace(addr))
	if err != nil {
		return addr
	}
	parsed = parsed.Unmap().WithZone("")
	if parsed.Is4() {
		return parsed.String()
	}
	prefix, err := parsed.Prefix(rateLimitV6Bits)
	if err != nil {
		return parsed.String()
	}
	return prefix.String()
}

// ClientIP resolves the caller address used for rate limiting and audit logs.
//
// X-Forwarded-For / X-Real-IP are attacker-controlled unless a trusted proxy
// rewrites them, so honouring them unconditionally lets anyone bypass the login
// rate limiter by varying a header.
// They are consulted only when both hold:
//
//   - the deployment declares TRUST_PROXY_HEADERS=true, and
//   - the peer the request actually arrived from (RemoteAddr) is inside
//     TRUSTED_PROXY_CIDRS — loopback by default.
//
// The second condition is what the first never had: with it alone, anybody
// who could reach the API's socket directly (a published port, a neighbouring
// container, a misrouted vhost) chose their own address.
//
// From a trusted peer the address is the right-to-left X-Forwarded-For walk
// over trusted hops; X-Real-IP is read only when no X-Forwarded-For came.
func ClientIP(r *http.Request) string {
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		peer = host
	}
	if !trustProxyHeaders() {
		return peer
	}
	trusted := trustedProxies()
	if !addrInPrefixes(peer, trusted) {
		if r.Header.Get("X-Real-IP") != "" || r.Header.Get("X-Forwarded-For") != "" {
			// Once per process: either somebody is spoofing, or the proxy
			// reaches this process from an address TRUSTED_PROXY_CIDRS does
			// not name (a Docker bridge gateway, typically) and every client
			// is being rate-limited as that one address.
			untrustedPeerOnce.Do(func() {
				slog.Error("security: ignoring forwarding headers from a peer outside "+TrustedProxyCIDRsEnv,
					"peer", peer, "remedy", "set "+TrustedProxyCIDRsEnv+" to the proxy's address or network")
			})
		}
		return peer
	}

	// X-Forwarded-For first, X-Real-IP only when there is none. A proxy that
	// sends both appends its peer to the first, which the walk below finds; it
	// was the second that was believed, and a proxy that passes a caller's
	// X-Real-IP through untouched handed the caller the choice of address.
	xff := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if strings.TrimSpace(xff) == "" {
		if xrip := validIP(r.Header.Get("X-Real-IP")); xrip != "" {
			return xrip
		}
		return peer
	}
	// Every X-Forwarded-For line, in order: a proxy that adds a line of its own
	// rather than appending to the caller's puts the address it saw last.
	parts := strings.Split(xff, ",")
	// Each trusted proxy appends the address it received the request from,
	// so the chain is read from the right: skip hops that are themselves
	// trusted proxies, and the first one that is not is the client. The
	// left-most values can be supplied by the caller and are never reached
	// while an untrusted hop stands to their right.
	for idx := len(parts) - 1; idx >= 0; idx-- {
		ip := validIP(parts[idx])
		if ip == "" {
			continue
		}
		if idx > 0 && addrInPrefixes(ip, trusted) {
			continue
		}
		return ip
	}
	return peer
}

// TrustedProxyCIDRsEnv names the peers whose forwarding headers are believed.
const TrustedProxyCIDRsEnv = "TRUSTED_PROXY_CIDRS"

// defaultTrustedProxies is loopback: nginx on the same host.
var defaultTrustedProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
}

var untrustedPeerOnce sync.Once

// The widest trusted-proxy ranges ReportTrustedProxies passes in silence.
const (
	trustedProxyV4Bits = 24
	trustedProxyV6Bits = 64
)

// ReportTrustedProxies logs one warning, at startup, when forwarding headers
// are believed (TRUST_PROXY_HEADERS) from a range wider than a /24 or a /64.
// Every address in the list may choose the client address the rate limiters,
// and the audit see — a whole Docker address space
// (172.16.0.0/12) takes in the package containers that share the API's
// network. Loopback is not counted: it is this host. Never a reason not to
// start: the deployment may have no such neighbours.
func ReportTrustedProxies() {
	if !trustProxyHeaders() {
		return
	}
	var wide []string
	for _, prefix := range trustedProxies() {
		limit := trustedProxyV6Bits
		if prefix.Addr().Is4() {
			limit = trustedProxyV4Bits
		}
		if prefix.Bits() < limit && !prefix.Addr().IsLoopback() {
			wide = append(wide, prefix.String())
		}
	}
	if len(wide) > 0 {
		slog.Warn("security: "+TrustedProxyCIDRsEnv+" trusts a wide range; every address in it may set the client address",
			"ranges", strings.Join(wide, ","), "remedy", "name only the reverse proxy's own address (docs/OPERATIONS.md)")
	}
}

// trustedCache holds the parsed list for the raw value it was parsed from, so
// that a test changing the environment is honoured and production parses once.
var trustedCache atomic.Pointer[trustedProxyList]

type trustedProxyList struct {
	raw      string
	prefixes []netip.Prefix
}

func trustedProxies() []netip.Prefix {
	raw := strings.TrimSpace(os.Getenv(TrustedProxyCIDRsEnv))
	if cached := trustedCache.Load(); cached != nil && cached.raw == raw {
		return cached.prefixes
	}
	list := &trustedProxyList{raw: raw, prefixes: ParseTrustedProxyCIDRs(raw)}
	trustedCache.Store(list)
	return list.prefixes
}

// ParseTrustedProxyCIDRs reads a comma- or space-separated list of CIDRs or bare
// addresses. Empty is the loopback default; an entry that does not parse is
// dropped with a warning, and a list of nothing but typos is loopback too —
// never "everybody".
func ParseTrustedProxyCIDRs(raw string) []netip.Prefix {
	var prefixes []netip.Prefix
	for _, token := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		if prefix, err := netip.ParsePrefix(token); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(token); err == nil {
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		slog.Warn("security: ignoring a trusted proxy entry that is not a CIDR",
			"env", TrustedProxyCIDRsEnv, "value", token)
	}
	if len(prefixes) == 0 {
		return defaultTrustedProxies
	}
	return prefixes
}

func addrInPrefixes(raw string, prefixes []netip.Prefix) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func validIP(raw string) string {
	ip := strings.TrimSpace(raw)
	if net.ParseIP(ip) == nil {
		return ""
	}
	return ip
}

func trustProxyHeaders() bool { return config.EnvBool("TRUST_PROXY_HEADERS", false) }
