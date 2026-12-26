package main

import (
	"context"
	stdcrypto "crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/eid-mongolia-sdk-go"
)

// fakeEID behaves like eidmongolia.mn: it takes a request and signs the answer
// as the person's phone does, under a root of the test's own. Every test then
// makes one thing wrong.
type fakeEID struct {
	*httptest.Server
	root   *x509.Certificate
	key    *rsa.PrivateKey // the person's
	cert   *x509.Certificate
	sent   map[string]any
	path   string
	flow   string
	end    string
	status int
	person map[string]any
	tamper bool

	noCallback bool
}

const civil = "100000000017"

func certificate(t *testing.T, subject pkix.Name, parent *x509.Certificate, public *rsa.PublicKey, signer *rsa.PrivateKey) *x509.Certificate {
	t.Helper()
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	c := &x509.Certificate{SerialNumber: serial, Subject: subject, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment}
	if parent == nil {
		parent, c.IsCA, c.KeyUsage = c, true, x509.KeyUsageCertSign
	} else {
		c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, c, parent, public, signer)
	if err != nil {
		t.Fatal(err)
	}
	if c, err = x509.ParseCertificate(der); err != nil {
		t.Fatal(err)
	}
	return c
}

func newFakeEID(t *testing.T) *fakeEID {
	t.Helper()
	rootKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	f := &fakeEID{flow: "Notification", end: "OK", status: 200, person: map[string]any{"firstName": "Болд", "lastName": "Дорж",
		"firstNameEn": "Bold", "lastNameEn": "Dorj", "civilId": civil, "birthDate": "1990-01-11", "gender": "M", "geID": 42}}
	f.key, _ = rsa.GenerateKey(rand.Reader, 2048)
	f.root = certificate(t, pkix.Name{CommonName: "Test root"}, nil, &rootKey.PublicKey, rootKey)
	f.cert = certificate(t, pkix.Name{CommonName: "Bold", SerialNumber: personPrefix + civil}, f.root, &f.key.PublicKey, rootKey)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/authentication/") {
			f.path = r.URL.Path
			_ = json.NewDecoder(r.Body).Decode(&f.sent)
			if f.noCallback && f.sent["initialCallbackUrl"] != nil {
				f.sent = nil
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(f.status)
			_ = json.NewEncoder(w).Encode(map[string]any{"sessionID": "s-1", "sessionToken": "token", "sessionSecret": base64.StdEncoding.EncodeToString([]byte("secret")),
				"deviceLinkBase": "https://eidmongolia.mn/device-link", "vc": map[string]any{"type": "alphaNumeric5", "value": "04899"}})
			return
		}
		_ = json.NewEncoder(w).Encode(f.session())
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeEID) session() map[string]any {
	if f.end != "OK" {
		return map[string]any{"state": "COMPLETE", "result": map[string]any{"endResult": f.end}}
	}
	random := base64.StdEncoding.EncodeToString([]byte("123456789012345678901234"))
	users := eid.UserChallengeOf(proof)
	str := func(k string) string { s, _ := f.sent[k].(string); return s }
	challenge := str("rpChallenge")
	if p, ok := f.sent["signatureProtocolParameters"].(map[string]any); ok {
		challenge, _ = p["rpChallenge"].(string)
	}
	if f.tamper {
		challenge = random
	}
	digest := sha512.Sum512(eid.BuildACSPV2Payload(eid.ACSPV2Params{ServerRandom: random, RPChallenge: challenge, UserChallenge: users,
		RelyingPartyName: str("relyingPartyName"), Interactions: str("interactions"), InteractionTypeUsed: "displayTextAndPIN", FlowType: f.flow, InitialCallbackURL: f.callback()}))
	sig, _ := rsa.SignPSS(rand.Reader, f.key, stdcrypto.SHA512, digest[:], &rsa.PSSOptions{SaltLength: 64})
	return map[string]any{"state": "COMPLETE", "signatureProtocol": "ACSP_V2", "interactionTypeUsed": "displayTextAndPIN", "person": f.person,
		"result": map[string]any{"endResult": "OK", "documentNumber": "DOC-1"},
		"cert":   map[string]any{"value": base64.StdEncoding.EncodeToString(f.cert.Raw), "certificateLevel": "QUALIFIED"},
		"signature": map[string]any{"value": base64.StdEncoding.EncodeToString(sig), "serverRandom": random, "userChallenge": users, "flowType": f.flow, "initialCallbackUrl": f.callback(),
			"signatureAlgorithm": "rsassa-pss", "signatureAlgorithmParameters": map[string]any{"hashAlgorithm": "SHA-512", "saltLength": 64, "trailerField": "0xbc",
				"maskGenAlgorithm": map[string]any{"algorithm": "id-mgf1", "parameters": map[string]any{"hashAlgorithm": "SHA-512"}}}}}
}

// proof is what the application comes back with.
const proof = "abcdefghijklmnopqrstuvwxyz012345"

func (f *fakeEID) callback() string {
	if f.flow != "Web2App" {
		return ""
	}
	s, _ := f.sent["initialCallbackUrl"].(string)
	return s
}

func TestAnApprovalOnTheSamePhoneNeedsItsProof(t *testing.T) {
	ctx, back := context.Background(), "https://sso.example.mn/auth/eid/callback"
	f := newFakeEID(t)
	f.flow = "Web2App"
	e := f.provider(t, eid.RevocationGood, nil)
	b, err := e.show(ctx, "x", back)
	if err != nil || !strings.Contains(e.app(b.state), "deviceLinkType=Web2App") {
		t.Fatalf("%v %s", err, e.app(b.state))
	}
	if link, err := e.link(b.state); err == nil {
		t.Errorf("it is shown as a code too: %s", link)
	}
	// Whoever sent the link to another phone waits for ever.
	if got, _, err := e.result(ctx, b.state); got != waiting || err != nil {
		t.Errorf("without the proof: %v %v", got, err)
	}
	if e.returned(b.state, "another", proof) != nil || e.returned(b.state, "s-1", "short") != nil {
		t.Error("another request's proof is taken")
	}
	if got, _, _ := e.result(ctx, e.returned(b.state, "s-1", strings.Repeat("x", 32))); got != refused {
		t.Errorf("a made-up proof: %v", got)
	}
	if e.back(b.state) || !e.back(e.returned(b.state, "s-1", proof)) {
		t.Error("it is not known whether the application came back")
	}
	if got, who, err := e.result(ctx, e.returned(b.state, "s-1", proof)); got != approved || err != nil || who.id != civil {
		t.Errorf("with the proof: %v %v", got, err)
	}
	// Until eidmongolia.mn knows the address, the phone shows the code.
	f.noCallback, f.flow = true, "QR"
	if b, err = e.show(ctx, "x", back); err != nil || e.app(b.state) != "" {
		t.Fatalf("without the address: %v", err)
	}
	if got, _, _ := e.result(ctx, b.state); got != approved {
		t.Errorf("the code instead: %v", got)
	}
}

func TestTheRegisterNumberIsThePersonsToo(t *testing.T) {
	f := newFakeEID(t)
	f.person["regNo"] = "аб90011112"
	e := f.provider(t, eid.RevocationGood, nil)
	for number, want := range map[string]bool{"АБ90011112": true, "ӨҮ90011112": true, civil: true, "АБ9001111": false, "AB90011112": false} {
		if e.knows(number) != want {
			t.Errorf("knows %s is %v", number, !want)
		}
	}
	b, err := e.ask(context.Background(), "АБ90011112", "x")
	if err != nil {
		t.Fatal(err)
	}
	if _, who, _ := e.result(context.Background(), b.state); who == nil || !who.is("АБ90011112") || !who.is(civil) || who.is("ӨҮ90011112") || who.is("") {
		t.Errorf("%+v", who)
	}
}

func (f *fakeEID) provider(t *testing.T, revoked eid.RevocationStatus, problem error) *eidMongolia {
	t.Helper()
	e, err := newEIDMongolia(eid.Config{BaseURL: f.URL, Credentials: eid.Credentials{RPUUID: "00000000-0000-4000-8000-000000000001", RPName: "Test", APISecret: "rp_sk_test"},
		Trust: eid.TrustConfig{TrustAnchorsPEM: []string{string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.root.Raw}))}, IntermediatesPEM: []string{}, AllowAnyIssuer: true}},
		func(context.Context, *x509.Certificate, *x509.Certificate) (eid.RevocationStatus, error) {
			return revoked, problem
		}, eid.RevocationHardFail)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestAnApprovalOnThePhoneIsWhoThePersonIs(t *testing.T) {
	f := newFakeEID(t)
	e := f.provider(t, eid.RevocationGood, nil)
	b, err := e.ask(context.Background(), civil, "Үйлчилгээ")
	if err != nil || b.code != "04899" || !strings.HasSuffix(f.path, personPrefix+civil) {
		t.Fatalf("%+v %v %s", b, err, f.path)
	}
	shown, _ := base64.StdEncoding.DecodeString(f.sent["interactions"].(string))
	if !strings.Contains(string(shown), "Үйлчилгээ") {
		t.Errorf("the phone shows %s", shown)
	}
	got, who, err := e.result(context.Background(), b.state)
	if err != nil || got != approved || who.id != civil {
		t.Fatalf("%v %+v %v", got, who, err)
	}
	for claim, want := range map[string]string{"name": "Дорж Болд", "name#en": "Dorj Bold", "given_name": "Болд", "birthdate": "1990-01-11", "gender": "male", claimGerege: "42"} {
		if who.attributes[claim] != want {
			t.Errorf("%s is %q", claim, who.attributes[claim])
		}
	}
	// With a QR code nobody is named before.
	f.flow = "QR"
	if b, err = e.show(context.Background(), "Үйлчилгээ", ""); err != nil {
		t.Fatal(err)
	}
	if link, err := e.link(b.state); err != nil || !strings.HasPrefix(link, "https://eidmongolia.mn/device-link?") || strings.Contains(link, "secret") {
		t.Errorf("%s %v", link, err)
	}
	if got, who, err := e.result(context.Background(), b.state); err != nil || got != approved || who.id != civil {
		t.Errorf("%v %+v %v", got, who, err)
	}
	// A code that was shown, approved some other way, was passed on to somebody.
	f.flow = "Notification"
	if got, _, _ := e.result(context.Background(), b.state); got != refused {
		t.Errorf("another flow is %v", got)
	}
}

func TestAnAnswerThatDoesNotVerifyIsARefusal(t *testing.T) {
	for why, wrong := range map[string]func(*fakeEID){
		"another challenge": func(f *fakeEID) { f.tamper = true },
		"another key":       func(f *fakeEID) { f.key, _ = rsa.GenerateKey(rand.Reader, 2048) },
		"another root":      func(f *fakeEID) { f.cert = newFakeEID(t).cert },
		"refused":           func(f *fakeEID) { f.end = "USER_REFUSED" },
	} {
		f := newFakeEID(t)
		e := f.provider(t, eid.RevocationGood, nil)
		wrong(f)
		b, err := e.ask(context.Background(), civil, "x")
		if err != nil {
			t.Fatal(err)
		}
		if got, who, err := e.result(context.Background(), b.state); got != refused || who != nil || err != nil {
			t.Errorf("%s: %v %v %v", why, got, who, err)
		}
	}
	f := newFakeEID(t)
	e := f.provider(t, eid.RevocationRevoked, nil)
	b, _ := e.ask(context.Background(), civil, "x")
	if got, _, _ := e.result(context.Background(), b.state); got != refused {
		t.Errorf("a revoked certificate is %v", got)
	}
	// No answer about the certificate is no approval, and no refusal.
	e = f.provider(t, eid.RevocationUnknown, eid.ErrOCSPNoAnswer)
	if got, _, err := e.result(context.Background(), b.state); got != waiting || err == nil {
		t.Errorf("without OCSP: %v %v", got, err)
	}
	f.end = "TIMEOUT"
	if got, _, _ := e.result(context.Background(), b.state); got != expired {
		t.Errorf("a timeout is %v", got)
	}
}

func TestWhatIsSaidOfSomebodyElseIsNotTaken(t *testing.T) {
	f := newFakeEID(t)
	f.person["civilId"] = "100000000099"
	e := f.provider(t, eid.RevocationGood, nil)
	b, _ := e.ask(context.Background(), civil, "x")
	if got, who, err := e.result(context.Background(), b.state); err != nil || got != approved || who.id != civil || who.attributes["birthdate"] != "" || who.attributes[claimGerege] != "" {
		t.Errorf("%v %+v %v", got, who, err)
	}
}

func TestAWalletsPINIsNotTakenForEIDMongolia(t *testing.T) {
	f := newFakeEID(t)
	e := f.provider(t, eid.RevocationGood, nil)
	if _, err := e.answer(context.Background(), civil, "x", challenge{AuthFactorType: "PIN", Challenge: "1234"}); !errors.Is(err, errNotProven) || f.sent != nil {
		t.Errorf("a PIN: %v", err)
	}
	if who, err := e.answer(context.Background(), civil, "x", challenge{AuthFactorType: "WLA"}); err != nil || who.id != civil {
		t.Errorf("%v %v", who, err)
	}
	f.status = http.StatusNotFound
	if _, err := e.ask(context.Background(), civil, "x"); !errors.Is(err, errNoSuchPerson) {
		t.Errorf("a person who is not there: %v", err)
	}
	f.status = http.StatusServiceUnavailable
	if _, err := e.ask(context.Background(), civil, "x"); err == nil || errors.Is(err, errNoSuchPerson) {
		t.Errorf("eidmongolia.mn is down: %v", err)
	}
}
