package rp

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// testdata/devicelink_golden.json is the CA's own file (ca-eidmongolia-mn
// server/internal/crypto/testdata), copied byte for byte: SK's nine published
// examples and e-ID's six. Never edited here — a link this builder draws that
// differs from the CA's by one byte is a link the phone is refused with.
type goldenFile struct {
	Vectors []struct {
		Name  string `json:"name"`
		Input struct {
			DeviceLinkBase      string `json:"deviceLinkBase"`
			SchemeName          string `json:"schemeName"`
			SessionSecret       string `json:"sessionSecret"`
			DeviceLinkType      string `json:"deviceLinkType"`
			ElapsedSeconds      *int   `json:"elapsedSeconds"`
			SessionToken        string `json:"sessionToken"`
			SessionType         string `json:"sessionType"`
			Version             string `json:"version"`
			Lang                string `json:"lang"`
			SignatureProtocol   string `json:"signatureProtocol"`
			RPChallengeOrDigest string `json:"rpChallengeOrDigest"`
			RelyingPartyName    string `json:"relyingPartyName"`
			BrokeredRpName      string `json:"brokeredRpName"`
			Interactions        string `json:"interactions"`
			InitialCallbackURL  string `json:"initialCallbackUrl"`
		} `json:"input"`
		DeviceLink string `json:"deviceLink"`
	} `json:"vectors"`
	Invalid []struct {
		Name string `json:"name"`
		Link string `json:"link"`
	} `json:"invalid"`
}

func loadGolden(t *testing.T) goldenFile {
	t.Helper()
	raw, err := os.ReadFile("testdata/devicelink_golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g goldenFile
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Vectors) < 15 {
		t.Fatalf("only %d vectors", len(g.Vectors))
	}
	return g
}

func TestDeviceLinkGoldenVectorsAreByteIdentical(t *testing.T) {
	g := loadGolden(t)
	built := map[string]bool{}
	for _, v := range g.Vectors {
		in := v.Input
		if in.Version != "1.0" {
			t.Fatalf("%s: version %q", v.Name, in.Version)
		}
		secret, err := decodeSessionSecret(in.SessionSecret)
		if err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		elapsed := 0
		if in.ElapsedSeconds != nil {
			elapsed = *in.ElapsedSeconds
		}
		got, err := BuildDeviceLink(DeviceLinkInput{
			Base: in.DeviceLinkBase, Type: in.DeviceLinkType, Elapsed: elapsed,
			SessionToken: in.SessionToken, SessionType: in.SessionType, Lang: in.Lang,
			SchemeName: in.SchemeName, SignatureProtocol: in.SignatureProtocol, Challenge: in.RPChallengeOrDigest,
			RelyingPartyName: in.RelyingPartyName, BrokeredRPName: in.BrokeredRpName,
			InteractionsB64: in.Interactions, InitialCallbackURL: in.InitialCallbackURL, Secret: secret,
		})
		if err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		if got != v.DeviceLink {
			t.Errorf("%s:\n got %s\nwant %s", v.Name, got, v.DeviceLink)
		}
		built[got] = true
	}
	for _, bad := range g.Invalid {
		if built[bad.Link] {
			t.Errorf("invalid vector %s was drawn as a valid link", bad.Name)
		}
	}
}

func TestParseDeviceLinkMode(t *testing.T) {
	for raw, want := range map[string]DeviceLinkMode{"": DeviceLinkV3, "legacy": DeviceLinkLegacy, " V3 ": DeviceLinkV3} {
		if got, ok := ParseDeviceLinkMode(raw); !ok || got != want {
			t.Errorf("%q → %q %v", raw, got, ok)
		}
	}
	if got, ok := ParseDeviceLinkMode("v4"); ok || got != DeviceLinkV3 {
		t.Errorf("unknown mode must fall back to v3 and say so: %q %v", got, ok)
	}
}

// testSealer stands in for security.Sealer: reversible, and never the plain
// bytes, so a record that holds the secret in the clear is caught.
type testSealer struct{}

func (testSealer) Seal(p []byte) ([]byte, error) {
	out := append([]byte("sealed:"), p...)
	for i := 7; i < len(out); i++ {
		out[i] ^= 0x5a
	}
	return out, nil
}

func (testSealer) Open(c []byte) ([]byte, error) {
	if !bytes.HasPrefix(c, []byte("sealed:")) {
		return nil, errors.New("not sealed")
	}
	out := append([]byte(nil), c[7:]...)
	for i := range out {
		out[i] ^= 0x5a
	}
	return out, nil
}

const (
	testToken  = "eIDgoldenToken0123456789ABCDEFab"
	testSecret = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
)

// v3CA answers the anonymous start the way the CA does since device links v3.
func v3CA(t *testing.T, sent *map[string]any) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sent != nil {
			_ = json.NewDecoder(r.Body).Decode(sent)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sessionID": "s-v3", "sessionToken": testToken, "sessionSecret": testSecret,
			"deviceLinkBase": "https://ca.eidmongolia.mn/dl", "vc": "7310",
		})
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// authCodeOf recomputes a link's authCode the CA's way, from what was sent.
func authCodeOf(t *testing.T, sent map[string]any, link string) (string, string) {
	t.Helper()
	unprotected, code, ok := strings.Cut(link, "&authCode=")
	if !ok {
		t.Fatalf("no authCode in %s", link)
	}
	callback := ""
	if !strings.Contains(unprotected, "deviceLinkType=QR") {
		callback, _ = sent["initialCallbackUrl"].(string)
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	payload := strings.Join([]string{"smart-id", "ACSP_V2", sent["rpChallenge"].(string),
		b64(sent["relyingPartyName"].(string)), "", sent["interactions"].(string), callback, unprotected}, "|")
	key, _ := base64.StdEncoding.DecodeString(testSecret)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	return code, base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func TestV3HandsOutAProtectedQRAndAWeb2AppLink(t *testing.T) {
	var sent map[string]any
	c := NewClient(v3CA(t, &sent), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithDeviceLinks(DeviceLinkV3, testSealer{}))
	const callback = "https://nexus.gerege.net/auth/eid/callback?retScheme=googlechromes"
	started, err := c.QRInitiate(context.Background(), "Нэвтрэх", callback, "")
	if err != nil {
		t.Fatal(err)
	}
	if !started.QRRefresh {
		t.Fatal("a v3 QR must be marked for refresh")
	}
	const qrPrefix = "https://ca.eidmongolia.mn/dl?deviceLinkType=QR&elapsedSeconds=0&sessionToken=" + testToken + "&sessionType=auth&version=1.0&lang=mon&authCode="
	if !strings.HasPrefix(started.DeviceLinkURL, qrPrefix) {
		t.Fatalf("QR %s", started.DeviceLinkURL)
	}
	const webPrefix = "https://ca.eidmongolia.mn/dl?deviceLinkType=Web2App&sessionToken=" + testToken + "&sessionType=auth&version=1.0&lang=mon&authCode="
	if !strings.HasPrefix(started.DeviceLink, webPrefix) {
		t.Fatalf("same-device link %s", started.DeviceLink)
	}
	for _, link := range []string{started.DeviceLinkURL, started.DeviceLink} {
		if got, want := authCodeOf(t, sent, link); got != want {
			t.Errorf("authCode of %s is %s, the CA computes %s", link, got, want)
		}
		if strings.Contains(link, "sessionId=") || strings.Contains(link, "7310") {
			t.Errorf("a v3 link carries no session id or code: %s", link)
		}
	}

	// The record keeps the secret sealed, never as the CA sent it.
	cl := c.(*client)
	raw, _ := cl.store.Get(context.Background(), "s-v3")
	if bytes.Contains(raw, []byte(testSecret)) || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString([]byte(testSecret)))) {
		t.Fatal("the session secret is in the pending record in the clear")
	}
	rec, _ := cl.sent(context.Background(), "s-v3")
	if strings.Join(rec.FlowTypes, ",") != "QR,Web2App" {
		t.Fatalf("offered %v, want the two links handed out", rec.FlowTypes)
	}

	// Seven seconds later the QR is redrawn with elapsedSeconds=7.
	rec.ReceivedAt = rec.ReceivedAt.Add(-7 * time.Second)
	data, _ := json.Marshal(rec)
	_ = cl.store.Put(context.Background(), "s-v3", data, time.Minute)
	qr, err := c.QRLink(context.Background(), "s-v3")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(qr, "&elapsedSeconds=7&") {
		t.Fatalf("refreshed QR %s", qr)
	}
	if got, want := authCodeOf(t, sent, qr); got != want {
		t.Errorf("refreshed authCode %s, the CA computes %s", got, want)
	}
}

func TestV3WithoutACallbackIsAQRCodeAlone(t *testing.T) {
	c := NewClient(v3CA(t, nil), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithDeviceLinks(DeviceLinkV3, testSealer{}))
	started, err := c.QRInitiate(context.Background(), "Нэвтрэх", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if started.DeviceLink != "" || started.DeviceLinkURL == "" {
		t.Fatalf("link %q QR %q", started.DeviceLink, started.DeviceLinkURL)
	}
	rec, _ := c.(*client).sent(context.Background(), "s-v3")
	if strings.Join(rec.FlowTypes, ",") != "QR" {
		t.Fatalf("offered %v", rec.FlowTypes)
	}
	// A native app's own scheme is App2App.
	c = NewClient(v3CA(t, nil), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithDeviceLinks(DeviceLinkV3, testSealer{}))
	started, err = c.QRInitiate(context.Background(), "Нэвтрэх", "gerege-nexus://auth", "")
	if err != nil || !strings.Contains(started.DeviceLink, "deviceLinkType=App2App&") {
		t.Fatalf("native callback: %q %v", started.DeviceLink, err)
	}
}

func TestV3NeedsASealer(t *testing.T) {
	c := NewClient(v3CA(t, nil), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithDeviceLinks(DeviceLinkV3, nil))
	if _, err := c.QRInitiate(context.Background(), "Нэвтрэх", "", ""); err == nil {
		t.Fatal("v3 without a sealer must refuse rather than keep the secret in the clear")
	}
}

func TestLegacyKeepsTheStaticLinkAndDrawsNoV3QR(t *testing.T) {
	c := NewClient(v3CA(t, nil), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithDeviceLinks(DeviceLinkLegacy, testSealer{}))
	started, err := c.QRInitiate(context.Background(), "Нэвтрэх", "https://nexus.gerege.net/auth/eid/callback", "")
	if err != nil {
		t.Fatal(err)
	}
	const want = "https://ca.eidmongolia.mn/dl?sessionId=s-v3&vc=7310"
	if started.QRRefresh || started.DeviceLinkURL != want || started.DeviceLink != want {
		t.Fatalf("%+v", started)
	}
	if _, err := c.QRLink(context.Background(), "s-v3"); !errors.Is(err, ErrNoDeviceLink) {
		t.Fatalf("legacy session drew a v3 QR: %v", err)
	}
	// The fields are kept all the same, sealed, so the switch is exercised first.
	rec, _ := c.(*client).sent(context.Background(), "s-v3")
	if rec.SessionToken != testToken || len(rec.SessionSecretSealed) == 0 || rec.ReceivedAt.IsZero() {
		t.Fatalf("legacy record: %+v", rec)
	}
	if strings.Join(rec.FlowTypes, ",") != "QR,App2App,Web2App" {
		t.Fatalf("legacy offered %v", rec.FlowTypes)
	}
}

func TestTheDeviceLinkBaseMustBeAPlainHTTPSURL(t *testing.T) {
	for _, bad := range []string{"", "http://ca.eidmongolia.mn/dl", "https://ca.eidmongolia.mn/dl?x=1", "https://ca.eidmongolia.mn/dl#f", "https://u@ca.eidmongolia.mn/dl", "eidmongolia://approve"} {
		if _, ok := validDeviceLinkBase(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if got, ok := validDeviceLinkBase("https://ca.eidmongolia.mn/dl"); !ok || got != "https://ca.eidmongolia.mn/dl" {
		t.Errorf("the CA's base refused: %q", got)
	}
}
