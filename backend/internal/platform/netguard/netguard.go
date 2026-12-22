/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package netguard is the outbound client for addresses somebody other than
// the operator chose — a workspace's webhook (internal/domain/integration), a
// person's MCP connector (internal/domain/me).
//
// Whoever can save a connector chooses an address this server then connects to,
// with this server's network position. That is the whole shape of a server-side
// request forgery: a workspace administrator — who is not the operator of the
// deployment — types http://169.254.169.254/latest/meta-data/ into a webhook
// target and the platform fetches the cloud instance's credentials for them.
// The status and the provider's own words come back through last_error and the
// delivery log, so it is not even blind.
//
// The check that matters is at dial time, not at save time. A hostname resolves
// when the connection is made, so a name that answered with a public address
// when the form was submitted can answer with 127.0.0.1 an hour later, and a
// redirect can land anywhere. Control runs after resolution, on the concrete
// address, on every attempt and on every hop — which is the only place the
// decision is about where the socket is actually going.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"

	// Its floor for TLS must be on the default transport before Transport clones it.
	_ "github.com/gerege-systems/nexus-govstack/backend/internal/platform/outbound"
)

// allowPrivateEnv lets a deployment open its own private network to the guard.
//
// A self-hosted installation whose subscribers genuinely live on the same
// private network is a real configuration, and refusing to serve it would push
// the operator to a worse workaround. It is off by default because the
// deployments that need it know they do.
//
// What it opens is the private network, not everything: link-local space,
// where every major cloud answers with the instance's own credentials, stays
// refused (neverReachable) — no subscriber lives there.
// AllowPrivateEnv names the switch.
const AllowPrivateEnv = "INTEGRATION_ALLOW_PRIVATE_TARGETS"

// AllowPrivate reports whether the deployment opened its private network.
func AllowPrivate() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(AllowPrivateEnv))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// reservedPrefixes are the ranges netip's own predicates do not name.
var reservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // carrier NAT, RFC 6598
	netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),  // documentation
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved
	netip.MustParsePrefix("64:ff9b::/96"),  // NAT64, a way to reach IPv4 space
	// The same idea in other clothes: an IPv4 address carried inside an IPv6
	// one, which a tunnel or a translator on the path turns back into IPv4.
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64, RFC 8215
	netip.MustParsePrefix("2002::/16"),      // 6to4
	netip.MustParsePrefix("2001::/32"),      // Teredo
	netip.MustParsePrefix("::/96"),          // IPv4-compatible IPv6, deprecated
}

// instanceMetadataV6 is the one instance-metadata address that is not
// link-local: it sits in unique-local space, which the switch opens.
var instanceMetadataV6 = netip.MustParseAddr("fd00:ec2::254")

// IsInternal reports whether an address belongs to the deployment rather
// than to the internet. An address that cannot be parsed counts as internal:
// the failure mode of this function has to be refusal.
func IsInternal(addr netip.Addr) bool {
	// ::ffff:127.0.0.1 is 127.0.0.1 wearing a hat. The zone goes too: a prefix
	// never contains a zoned address, whatever its bits say.
	addr = addr.Unmap().WithZone("")
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() {
		return true
	}
	for _, prefix := range reservedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// neverReachable reports whether an address stays refused even where the
// deployment opened its private network: link-local space and the instance
// metadata service. The switch exists for subscribers on a private network,
// and none of them lives at an address whose answer is the host's credentials.
func neverReachable(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	return !addr.IsValid() || addr.IsLinkLocalUnicast() || addr == instanceMetadataV6
}

// Refused reports whether this deployment will not connect to an address:
// anything internal by default, and only what neverReachable names once the
// private network was opened.
func Refused(addr netip.Addr) bool {
	if AllowPrivate() {
		return neverReachable(addr)
	}
	return IsInternal(addr)
}

// control is the dialer's Control: it runs after resolution, on the address
// the socket is about to connect to, before a packet leaves. However the host
// was written — a name, a decimal or an octal number — this is what it became.
func control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("refused to connect to %q: it is not an address", address)
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || Refused(addr) {
		return fmt.Errorf(
			"refused to connect to %s: it is inside the deployment's own network, "+
				"not on the internet", host)
	}
	return nil
}

// proxyFromEnvironment is http.ProxyFromEnvironment; a test stands in for it,
// because the real one reads the environment once per process.
var proxyFromEnvironment = http.ProxyFromEnvironment

// proxy decides whether a request goes through the environment's HTTP proxy.
//
// A dial through a proxy is a dial to the proxy: Control sees the proxy's
// address and the proxy resolves the destination, so nothing here judges where
// the request really lands. While the guard is whole the transport therefore
// connects directly. A deployment that reaches the internet through a proxy on
// its own network sets INTEGRATION_ALLOW_PRIVATE_TARGETS — it had to already,
// the proxy being an internal address — and from then on what the proxy may
// reach is the proxy's to decide.
func proxy(r *http.Request) (*url.URL, error) {
	if !AllowPrivate() {
		return nil, nil
	}
	return proxyFromEnvironment(r)
}

// Transport builds the guarded transport on its own, for a caller that sets
// its own redirect policy (internal/platform/eid/sign, the signer's images).
//
// The guard sits on the transport rather than on the callers, so a connector
// added later cannot forget it, and so it covers the addresses no caller ever
// sees: the second answer of a round-robin DNS name, and each hop of a
// redirect chain.
func Transport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   control,
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dialer.DialContext
	transport.Proxy = proxy
	return transport
}

// Client builds a client that refuses the deployment's own network.
//
// A redirect from https to plain http is refused: the request's credentials
// (a connector's bearer token) would follow it in the clear.
func Client(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: Transport(), CheckRedirect: noDowngrade}
}

func noDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("netguard: too many redirects")
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("netguard: refused a redirect from https to " + req.URL.Scheme)
	}
	return nil
}
