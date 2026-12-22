package federation

import (
	"strings"
	"testing"
)

func TestPeersFromTheEnvironment(t *testing.T) {
	env := map[string]string{
		"SSO_PEERS":                    "nexus, Bad_Key, github, sso, missing, plain, nexus",
		"SSO_PEER_NEXUS_ISSUER":        "https://nexus.gerege.net/",
		"SSO_PEER_NEXUS_CLIENT_ID":     "contract-mn",
		"SSO_PEER_NEXUS_NAME":          "Gerege Nexus",
		"SSO_PEER_MISSING_CLIENT_ID":   "x",
		"SSO_PEER_PLAIN_ISSUER":        "http://idp.example.mn",
		"SSO_PEER_PLAIN_CLIENT_ID":     "x",
		"SSO_PEER_PLAIN_CLIENT_SECRET": "s",
	}
	list, errs := peersFromEnv(func(k string) string { return env[k] }, "https://contract.mn")

	if len(list) != 1 {
		t.Fatalf("got %d peers, want only nexus: %+v", len(list), list)
	}
	nexus := list[0]
	if nexus.Key != "nexus" || !nexus.Peer || nexus.Name != "Gerege Nexus" || nexus.Issuer != "https://nexus.gerege.net" {
		t.Errorf("nexus parsed as %+v", nexus)
	}
	provider, err := nexus.Provider()
	if err != nil || provider == nil {
		t.Fatalf("nexus has no provider: %v", err)
	}
	cfg := provider.(*Client).Config()
	if cfg.ClientID != "contract-mn" || cfg.Confidential() {
		t.Errorf("client %q confidential=%v, want the public client contract-mn", cfg.ClientID, cfg.Confidential())
	}
	if cfg.RedirectURI != "https://contract.mn/api/v1/auth/nexus/callback" {
		t.Errorf("callback %q", cfg.RedirectURI)
	}
	if cfg.Scopes[0] != "openid" {
		t.Errorf("scopes %v do not start with openid", cfg.Scopes)
	}

	// One refusal each: the malformed key, github and sso (taken), missing
	// (no issuer), plain (not HTTPS) and the second nexus.
	want := []string{`"bad_key"`, `"github" is taken`, `"sso" is taken`, "SSO_PEER_MISSING_ISSUER", "SSO_PEER_PLAIN_ISSUER must use HTTPS", `"nexus" is taken`}
	if len(errs) != len(want) {
		t.Fatalf("got %d errors, want %d: %v", len(errs), len(want), errs)
	}
	for i, w := range want {
		if !strings.Contains(errs[i].Error(), w) {
			t.Errorf("error %d = %q, want it to mention %s", i, errs[i], w)
		}
	}
}

func TestNoPeersByDefault(t *testing.T) {
	list, errs := peersFromEnv(func(string) string { return "" }, "https://nexus.gerege.net")
	if len(list) != 0 || len(errs) != 0 {
		t.Fatalf("an unset SSO_PEERS gave %v, %v", list, errs)
	}
}
