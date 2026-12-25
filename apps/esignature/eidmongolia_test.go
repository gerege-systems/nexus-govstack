package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gerege-systems/eid-mongolia-sdk-go"
	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
)

// fakeEID behaves like eidmongolia.mn, with the certificates of the test
// provider. Every test then makes one thing wrong.
type fakeEID struct {
	*httptest.Server
	pki    *testProvider
	who    testCertificate
	paths  []string
	sent   map[string]any
	end    string
	status int
}

func newFakeEID(t *testing.T) (*fakeEID, *eidMongolia) {
	t.Helper()
	f := &fakeEID{end: "OK", status: 200}
	var err error
	if f.pki, err = newTestProvider(0); err != nil {
		t.Fatal(err)
	}
	if f.who, err = f.pki.citizen(bold); err != nil {
		t.Fatal(err)
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(f.session())
			return
		}
		f.paths, f.sent = append(f.paths, r.URL.Path), nil
		_ = json.NewDecoder(r.Body).Decode(&f.sent)
		w.WriteHeader(f.status)
		_ = json.NewEncoder(w).Encode(map[string]any{"sessionID": "s-1", "vc": map[string]any{"type": "alphaNumeric5", "value": "04899"}})
	}))
	t.Cleanup(f.Close)
	e, err := newEIDMongolia(eid.Config{BaseURL: f.URL, Credentials: eid.Credentials{RPUUID: "00000000-0000-4000-8000-000000000001", RPName: "Test", APISecret: "rp_sk_test"},
		Trust: eid.TrustConfig{TrustAnchorsPEM: []string{pemOf(f.pki.root.Raw)}, IntermediatesPEM: []string{pemOf(f.pki.issuing.Raw)}, AllowAnyIssuer: true}},
		func(_ context.Context, c, _ *x509.Certificate) (eid.RevocationStatus, error) {
			if f.pki.ended[c.SerialNumber.String()] {
				return eid.RevocationRevoked, nil
			}
			return eid.RevocationGood, nil
		}, f.pki.authority)
	if err != nil {
		t.Fatal(err)
	}
	return f, e
}

func (f *fakeEID) session() map[string]any {
	if f.end != "OK" {
		return map[string]any{"state": "COMPLETE", "result": map[string]any{"endResult": f.end}}
	}
	s := map[string]any{"state": "COMPLETE", "result": map[string]any{"endResult": "OK", "documentNumber": "DOC-1"},
		"cert": map[string]any{"value": base64.StdEncoding.EncodeToString(f.who.Raw), "certificateLevel": "QUALIFIED"}}
	if p, ok := f.sent["signatureProtocolParameters"].(map[string]any); ok {
		digest, _ := base64.StdEncoding.DecodeString(p["digest"].(string))
		signature, _ := rsa.SignPKCS1v15(rand.Reader, f.who.key, crypto.SHA256, digest)
		s["signatureProtocol"], s["interactionTypeUsed"] = "RAW_DIGEST_SIGNATURE", "displayTextAndPIN"
		s["signature"] = map[string]any{"value": base64.StdEncoding.EncodeToString(signature), "flowType": "Notification",
			"signatureAlgorithm": p["signatureAlgorithm"], "signatureAlgorithmParameters": map[string]any{"hashAlgorithm": "SHA-256"}}
	}
	return s
}

func TestAPhoneSignsForEIDMongolia(t *testing.T) {
	f, e := newFakeEID(t)
	ctx := context.Background()
	b, err := e.choose(ctx, bold)
	if err != nil || b.code != "04899" || !strings.HasSuffix(f.paths[0], personPrefix+bold) {
		t.Fatalf("%+v %v %v", b, err, f.paths)
	}
	got, h, err := e.chosen(ctx, b.state)
	if err != nil || got != approved || h.Device != "DOC-1" || h.Choice != "s-1" {
		t.Fatalf("%v %+v %v", got, h, err)
	}
	digest := sha256.Sum256([]byte("a"))
	if b, err = e.ask(ctx, *h, digest[:], crypto.SHA256, "A system: Гэрээ", "Гэрээ"); err != nil {
		t.Fatal(err)
	}
	shown, _ := base64.StdEncoding.DecodeString(f.sent["interactions"].(string))
	if !strings.Contains(string(shown), "A system: Гэрээ") || f.sent["linkedSessionID"] != "s-1" {
		t.Errorf("the phone was asked %v, and shows %s", f.sent, shown)
	}
	got, signature, err := e.signed(ctx, b.state)
	if err != nil || got != approved || !made(f.who.PublicKey, digest[:], crypto.SHA256, signature) {
		t.Fatalf("%v %v", got, err)
	}
	// Later it is asked by its device alone.
	h.Choice = ""
	if _, err = e.ask(ctx, *h, digest[:], crypto.SHA256, "x", "x"); err != nil || !strings.HasSuffix(f.paths[2], "/document/DOC-1") {
		t.Errorf("%v %v", err, f.paths)
	}

	// The authority is told of a finished document.
	at := f.pki.trust()
	ready, err := pades.Prepare(aPDF("x"), pades.PrepareOptions{SignerCert: h.Certificate, Chain: at.chainDER, VerifyPage: true, FileName: "x"})
	if err != nil {
		t.Fatal(err)
	}
	signature, err = rsa.SignPKCS1v15(rand.Reader, f.who.key, crypto.SHA256, ready.DTBS)
	if err != nil {
		t.Fatal(err)
	}
	done, err := pades.Complete(ctx, ready.State, signature, pades.CompleteOptions{HTTPClient: at.http, TSAURL: at.tsa, Roots: at.rootsDER})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.register(ctx, done, b.state); err != nil || len(f.paths) != 4 {
		t.Errorf("registering: %v %v", err, f.paths)
	}
}

func TestAnAnswerThatDoesNotVerifyIsARefusal(t *testing.T) {
	ctx := context.Background()
	digest := sha256.Sum256([]byte("a"))
	for why, wrong := range map[string]func(*fakeEID){
		"another key": func(f *fakeEID) { f.who.key, _ = rsa.GenerateKey(rand.Reader, 2048) },
		"another person's certificate": func(f *fakeEID) {
			f.who, _ = f.pki.citizen(saruul)
		},
		"another digest": func(f *fakeEID) {
			f.sent["signatureProtocolParameters"].(map[string]any)["digest"] = base64.StdEncoding.EncodeToString(make([]byte, 32))
		},
		"a refusal": func(f *fakeEID) { f.end = "USER_REFUSED" },
	} {
		f, e := newFakeEID(t)
		b, err := e.ask(ctx, holder{Certificate: f.who.Raw, Device: "DOC-1"}, digest[:], crypto.SHA256, "x", "x")
		if err != nil {
			t.Fatal(err)
		}
		wrong(f)
		if got, signature, err := e.signed(ctx, b.state); got != refused || signature != nil || err != nil {
			t.Errorf("%s: %v %v", why, got, err)
		}
	}
	f, e := newFakeEID(t)
	b, err := e.choose(ctx, bold)
	if err != nil {
		t.Fatal(err)
	}
	f.end = "TIMEOUT"
	if got, _, _ := e.chosen(ctx, b.state); got != expired {
		t.Errorf("a timeout is %v", got)
	}
	f.status = http.StatusNotFound
	if _, err := e.choose(ctx, bold); !errors.Is(err, errNoCertificate) {
		t.Errorf("a person who is not there: %v", err)
	}
	f.status = http.StatusServiceUnavailable
	if _, err := e.choose(ctx, bold); err == nil || errors.Is(err, errNoCertificate) {
		t.Errorf("eidmongolia.mn is down: %v", err)
	}
	if over, err := e.revoked(ctx, f.who.Certificate); over || err != nil {
		t.Errorf("a good certificate: %v %v", over, err)
	}
	f.pki.ended[f.who.SerialNumber.String()] = true
	if over, _ := e.revoked(ctx, f.who.Certificate); !over {
		t.Error("a revoked certificate is good")
	}
}
