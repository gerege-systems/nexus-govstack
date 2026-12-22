package rp

import (
	stdcrypto "crypto"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

// The Smart-ID RP-API v3 documentation's example (signature_protocols.html).
// The CA, its TypeScript SDK and the phone SDKs all pin this same vector; a
// builder that produces a different digest would verify nothing the CA signs.
func TestTheACSPPayloadMatchesTheSmartIDVector(t *testing.T) {
	p := acspParams{
		SchemeName:          "smart-id",
		ServerRandom:        "MTlop6EXCrQ6FOErcKjxUhbV",
		RPChallenge:         "GYS+yoah6emAcVDNIajwSs6UB/M95XrDxMzXBUkwQJ9YFDipXXzGpPc7raWcuc2+TEoRc7WvIZ/7dU/iRXenYg==",
		UserChallenge:       "GnsWXXEjTCKR89fj9uo5u5ReBZ9JR7_pezLAI5jMS00",
		RelyingPartyName:    "DEMO",
		BrokeredRpName:      "Example RP",
		InteractionsB64:     "W3sidHlwZSI6ImNvbmZpcm1hdGlvbk1lc3NhZ2UiLCJkaXNwbGF5VGV4dDIwMCI6IkxvbmdlciBkZXNjcmlwdGlvbiBvZiB0aGUgdHJhbnNhY3Rpb24gY29udGV4dCJ9LHsidHlwZSI6ImRpc3BsYXlUZXh0QW5kUElOIiwiZGlzcGxheVRleHQ2MCI6IlNob3J0IGRlc2NyaXB0aW9uIG9mIHRoZSB0cmFuc2FjdGlvbiBjb250ZXh0In1d",
		InteractionTypeUsed: "confirmationMessage",
		InitialCallbackURL:  "https://rp.example.com/callback-url?value=RrKjjT4aggzu27YBddX1bQ",
		FlowType:            "Web2App",
	}
	got := base64.StdEncoding.EncodeToString(acspDigest(stdcrypto.SHA512, p))
	const want = "pKOjbNl/5Fy8NfrFqsj6pSn8W8O+Ik8rM33QSsbyD3J9qDJvEm90SboUciuY4wHGWa0Pnq8BgT3NJKmJiUDfKg=="
	if got != want {
		t.Fatalf("digest differs:\n got  %s\n want %s\n payload=%q", got, want, acspPayload(p))
	}
	// Empty fields (no broker, no callback) stay as empty fields between separators.
	p.BrokeredRpName, p.InitialCallbackURL = "", ""
	if s := string(acspPayload(p)); !strings.Contains(s, "|REVNTw==||") || !strings.Contains(s, "|confirmationMessage||Web2App") {
		t.Fatalf("an empty field lost its separator: %s", s)
	}
}

func TestTheEmbeddedTrustStoreLoads(t *testing.T) {
	ts, err := DefaultTrustStore()
	if err != nil {
		t.Fatal(err)
	}
	// The national root is the only anchor (the self-signed and DPoD-era
	// issuing CAs were retired 2026-09-26); MDDC, Gerege Issuing CA and the
	// two e-ID issuing CAs are intermediates.
	if ts.Anchors != 1 || ts.Links != 4 {
		t.Fatalf("anchors=%d intermediates=%d, expected 1 and 4", ts.Anchors, ts.Links)
	}
	// The default citizen issuer is the embedded 04, and 05 is not one.
	skis := map[string]string{}
	for _, name := range []string{"04-eid-mongolia-issuing-ca.pem", "05-eid-mongolia-org-issuing-ca.pem"} {
		raw, err := trustFS.ReadFile("trust/" + name)
		if err != nil {
			t.Fatal(err)
		}
		certs, err := parsePEMCertificates(raw)
		if err != nil {
			t.Fatal(err)
		}
		skis[name] = hex.EncodeToString(certs[0].SubjectKeyId)
	}
	if skis["04-eid-mongolia-issuing-ca.pem"] != citizenIssuerSKIDefault {
		t.Fatalf("embedded 04 has SKI %s, the default citizen issuer is %s", skis["04-eid-mongolia-issuing-ca.pem"], citizenIssuerSKIDefault)
	}
	if len(ts.CitizenIssuers) != 1 || !ts.CitizenIssuers[citizenIssuerSKIDefault] || ts.CitizenIssuers[skis["05-eid-mongolia-org-issuing-ca.pem"]] {
		t.Fatalf("default citizen issuers: %v", ts.CitizenIssuers)
	}
	if err := ts.AddPEM([]byte("not a pem")); err == nil {
		t.Fatal("garbage must not be accepted as a trust anchor")
	}
}
