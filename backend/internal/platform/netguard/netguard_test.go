package netguard

import (
	"net/http"
	"net/netip"
	"net/url"
	"testing"
	"time"
)

// Every range the guard names, by the reason it is there. An address that is
// somebody's internal network — or a way of writing one — is not the internet.
func TestIsInternalCoversEveryRangeItNames(t *testing.T) {
	cases := []struct {
		addr     string
		internal bool
		why      string
	}{
		{"127.0.0.1", true, "loopback"},
		{"127.255.255.254", true, "loopback, the far end of the /8"},
		{"::1", true, "IPv6 loopback"},
		{"0.0.0.0", true, "unspecified"},
		{"::", true, "IPv6 unspecified"},
		{"10.1.2.3", true, "RFC 1918"},
		{"172.16.5.9", true, "RFC 1918"},
		{"172.31.255.254", true, "RFC 1918, the end of the /12"},
		{"192.168.1.1", true, "RFC 1918"},
		{"169.254.169.254", true, "link-local, the instance metadata service"},
		{"fe80::1", true, "IPv6 link-local"},
		{"fe80::1%eth0", true, "IPv6 link-local with a zone"},
		{"fd00::1", true, "IPv6 unique local"},
		{"fd00:ec2::254", true, "the instance metadata service over IPv6"},
		{"224.0.0.1", true, "multicast"},
		{"ff02::1", true, "IPv6 multicast"},
		{"100.64.0.1", true, "carrier NAT"},
		{"100.127.255.254", true, "carrier NAT, the end of the /10"},
		{"192.0.0.8", true, "IETF protocol assignments"},
		{"192.0.2.10", true, "documentation"},
		{"198.18.0.1", true, "benchmarking"},
		{"198.19.255.254", true, "benchmarking, the end of the /15"},
		{"240.0.0.1", true, "reserved"},
		{"255.255.255.255", true, "broadcast, inside the reserved /4"},
		{"::ffff:127.0.0.1", true, "IPv4-mapped loopback"},
		{"::ffff:10.0.0.5", true, "IPv4-mapped private"},
		{"::ffff:169.254.169.254", true, "IPv4-mapped link-local"},
		{"64:ff9b::7f00:1", true, "NAT64"},
		{"64:ff9b:1::a00:5", true, "local-use NAT64"},
		{"2002:7f00:1::1", true, "6to4"},
		{"2002:a9fe:a9fe::", true, "6to4 over a link-local address"},
		{"2002:a00:5::1%eth0", true, "6to4 with a zone"},
		{"2001::1", true, "Teredo"},
		{"2001:0:ffff:ffff::1", true, "Teredo, the end of the /32"},
		{"::7f00:1", true, "IPv4-compatible IPv6"},
		{"::a00:5", true, "IPv4-compatible IPv6 over a private address"},

		{"8.8.8.8", false, "a public address"},
		{"203.0.113.10", false, "an ordinary subscriber in the tests"},
		{"100.128.0.1", false, "just past carrier NAT"},
		{"172.32.0.1", false, "just past RFC 1918"},
		{"198.20.0.1", false, "just past benchmarking"},
		{"::ffff:8.8.8.8", false, "IPv4-mapped public"},
		{"2001:4860:4860::8888", false, "public IPv6, next to Teredo and not in it"},
		{"2001:1::1", false, "just past Teredo"},
		{"2003::1", false, "just past 6to4"},
		{"2606:4700:4700::1111", false, "public IPv6"},
	}
	for _, c := range cases {
		addr, err := netip.ParseAddr(c.addr)
		if err != nil {
			t.Fatalf("parse %q: %v", c.addr, err)
		}
		if got := IsInternal(addr); got != c.internal {
			t.Errorf("IsInternal(%s) = %v, want %v (%s)", c.addr, got, c.internal, c.why)
		}
	}
	if !IsInternal(netip.Addr{}) {
		t.Error("an address that is not one was treated as the internet")
	}
}

// The decision is made on the address the socket is about to connect to, so
// the same table holds for the dialer, in the form the dialer sees it.
func TestTheDialerJudgesTheAddressItIsAboutToConnectTo(t *testing.T) {
	t.Setenv(AllowPrivateEnv, "")
	refused := []string{
		"127.0.0.1:80", "[::1]:443", "10.0.0.5:8080", "169.254.169.254:80",
		"[::ffff:192.168.0.5]:443", "[2002:a00:5::1]:443", "[2001::1]:443",
		"[::a00:5]:443", "[64:ff9b::a00:5]:443", "100.64.0.1:443",
		"[fe80::1%eth0]:443",
		"subscriber.example:443", // a name is never what a socket connects to
		"10.0.0.5",               // and neither is an address without a port
	}
	for _, address := range refused {
		if err := control("tcp", address, nil); err == nil {
			t.Errorf("the dialer would connect to %s", address)
		}
	}
	for _, address := range []string{"8.8.8.8:443", "[2606:4700:4700::1111]:443", "[::ffff:8.8.8.8]:443"} {
		if err := control("tcp", address, nil); err != nil {
			t.Errorf("the dialer refused an internet address %s: %v", address, err)
		}
	}
}

// The switch opens the deployment's private network. It does not open the
// addresses where a cloud answers with the instance's own credentials.
func TestTheSwitchOpensThePrivateNetworkAndNotInstanceMetadata(t *testing.T) {
	t.Setenv(AllowPrivateEnv, "true")
	for _, address := range []string{
		"127.0.0.1:8080", "[::1]:8080", "10.0.0.5:80", "192.168.1.20:80",
		"100.64.0.1:80", "[fd00::1]:80", "8.8.8.8:443",
	} {
		if err := control("tcp", address, nil); err != nil {
			t.Errorf("private targets are allowed and the dialer refused %s: %v", address, err)
		}
	}
	for _, address := range []string{
		"169.254.169.254:80", "169.254.0.1:80", "[::ffff:169.254.169.254]:80",
		"[fe80::1]:80", "[fe80::1%eth0]:80", "[fd00:ec2::254]:80",
	} {
		if err := control("tcp", address, nil); err == nil {
			t.Errorf("private targets are allowed and the dialer would connect to %s", address)
		}
	}

	t.Setenv(AllowPrivateEnv, "")
	if !Refused(netip.MustParseAddr("10.0.0.5")) {
		t.Error("with the switch off a private address was not refused")
	}
}

// Through a proxy the dialer only ever sees the proxy, so while the guard is
// whole the environment's proxy is not used; it is once the deployment opened
// its private network, which a proxy on that network needed anyway.
func TestTheEnvironmentProxyIsUsedOnlyWherePrivateTargetsAreAllowed(t *testing.T) {
	configured, err := url.Parse("http://proxy.internal:3128")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	original := proxyFromEnvironment
	proxyFromEnvironment = func(*http.Request) (*url.URL, error) { return configured, nil }
	t.Cleanup(func() { proxyFromEnvironment = original })

	transport, ok := Client(time.Second).Transport.(*http.Transport)
	if !ok || transport.Proxy == nil {
		t.Fatal("the guarded client's transport does not decide its own proxy")
	}
	req, err := http.NewRequest(http.MethodGet, "https://subscriber.example/hook", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}

	t.Setenv(AllowPrivateEnv, "")
	if got, err := transport.Proxy(req); err != nil || got != nil {
		t.Errorf("with the guard whole the request would go through %v (%v)", got, err)
	}
	t.Setenv(AllowPrivateEnv, "true")
	if got, err := transport.Proxy(req); err != nil || got != configured {
		t.Errorf("with private targets allowed the proxy was %v (%v), want the environment's", got, err)
	}
}
