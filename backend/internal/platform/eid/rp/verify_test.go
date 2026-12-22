package rp

import (
	"context"
	stdcrypto "crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A fake CA that behaves like the real one: it records what the relying party
// sent, and when polled it signs the ACSP_V2 payload with a citizen key whose
// certificate chains to a root of the test's own making. What the tests then
// vary is one thing at a time — the chain, the level, the signature, the
// person block — and each must be refused for its own reason.

type fakeChain struct {
	root, issuing   *x509.Certificate
	rootKey, issKey *rsa.PrivateKey
	trust           *TrustStore
}

func newFakeChain(t *testing.T) *fakeChain {
	t.Helper()
	rootKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	root := selfSigned(t, rootKey, "Test National Root", true)
	issKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	issuing := issue(t, root, rootKey, &issKey.PublicKey, pkix.Name{CommonName: "Test Issuing CA"}, true, nil)
	ts := &TrustStore{Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool()}
	ts.Roots.AddCert(root)
	ts.Anchors++
	ts.Intermediates.AddCert(issuing)
	ts.Links++
	ts.CitizenIssuers = map[string]bool{hex.EncodeToString(issuing.SubjectKeyId): true}
	return &fakeChain{root: root, issuing: issuing, rootKey: rootKey, issKey: issKey, trust: ts}
}

func selfSigned(t *testing.T, key *rsa.PrivateKey, cn string, ca bool) *x509.Certificate {
	t.Helper()
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: ca, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c
}

func issue(t *testing.T, parent *x509.Certificate, parentKey any, pub any, subject pkix.Name, ca bool, eku []x509.ExtKeyUsage) *x509.Certificate {
	t.Helper()
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tpl := &x509.Certificate{
		SerialNumber: serial, Subject: subject,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: ca, BasicConstraintsValid: true, ExtKeyUsage: eku,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	}
	if ca {
		tpl.KeyUsage |= x509.KeyUsageCertSign
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, parent, pub, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return c
}

// citizen is a leaf key + certificate issued by the fake chain.
type citizen struct {
	key  any // *rsa.PrivateKey or *ecdsa.PrivateKey
	cert *x509.Certificate
}

func (fc *fakeChain) citizen(t *testing.T, civilID string, ec bool) *citizen {
	t.Helper()
	subject := pkix.Name{CommonName: "Болд", SerialNumber: "PNOMN-" + civilID}
	eku := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	if ec {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return &citizen{key: k, cert: issue(t, fc.issuing, fc.issKey, &k.PublicKey, subject, false, eku)}
	}
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	return &citizen{key: k, cert: issue(t, fc.issuing, fc.issKey, &k.PublicKey, subject, false, eku)}
}

// fakeCA is the HTTP side: initiate records the body, session signs.
type fakeCA struct {
	t       *testing.T
	sent    map[string]any // the last initiate body
	who     *citizen
	level   string
	alg     string // rsassa-pss | sha256WithRSAEncryption | ecdsa-with-SHA256
	flow    string
	civilID string // what the person block says
	tamper  func(payload []byte) []byte
	srv     *httptest.Server
	// signedCallback, when set, is the initialCallbackUrl the CA signs over
	// and reports in signature.initialCallbackUrl (CA !191); nil is a CA that
	// signs over the callback it was sent and does not say so.
	signedCallback *string
}

func (f *fakeCA) start(t *testing.T) string {
	t.Helper()
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/authentication/") {
			f.sent = map[string]any{}
			_ = json.NewDecoder(r.Body).Decode(&f.sent)
			_ = json.NewEncoder(w).Encode(map[string]any{"sessionID": "s-1", "vc": "0489"})
			return
		}
		_ = json.NewEncoder(w).Encode(f.session())
	}))
	t.Cleanup(f.srv.Close)
	return f.srv.URL
}

func (f *fakeCA) session() map[string]any {
	serverRandom := base64.StdEncoding.EncodeToString([]byte("123456789012345678901234"))
	userChallenge := base64.RawURLEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwxyz012345"))
	str := func(k string) string { s, _ := f.sent[k].(string); return s }
	callback := str("initialCallbackUrl")
	if f.signedCallback != nil {
		callback = *f.signedCallback
	}
	payload := acspPayload(acspParams{
		SchemeName: "smart-id", ServerRandom: serverRandom, RPChallenge: str("rpChallenge"),
		UserChallenge: userChallenge, RelyingPartyName: str("relyingPartyName"),
		InteractionsB64: str("interactions"), InteractionTypeUsed: "displayTextAndPIN",
		InitialCallbackURL: callback, FlowType: f.flow,
	})
	if f.tamper != nil {
		payload = f.tamper(payload)
	}
	digest := sha256.Sum256(payload)
	var sig []byte
	var params any
	switch f.alg {
	case "ecdsa-with-SHA256":
		sig, _ = ecdsa.SignASN1(rand.Reader, f.who.key.(*ecdsa.PrivateKey), digest[:])
	case "sha256WithRSAEncryption":
		sig, _ = rsa.SignPKCS1v15(rand.Reader, f.who.key.(*rsa.PrivateKey), stdcrypto.SHA256, digest[:])
	default:
		sig, _ = rsa.SignPSS(rand.Reader, f.who.key.(*rsa.PrivateKey), stdcrypto.SHA256, digest[:], &rsa.PSSOptions{SaltLength: 32})
		params = map[string]any{"hashAlgorithm": "SHA-256", "saltLength": 32, "trailerField": "0xbc",
			"maskGenAlgorithm": map[string]any{"algorithm": "id-mgf1", "parameters": map[string]any{"hashAlgorithm": "SHA-256"}}}
	}
	answer := map[string]any{
		"state": "COMPLETE", "signatureProtocol": "ACSP_V2", "interactionTypeUsed": "displayTextAndPIN",
		"result": map[string]any{"endResult": "OK", "documentNumber": "DOC-1"},
		"cert":   map[string]any{"value": base64.StdEncoding.EncodeToString(f.who.cert.Raw), "certificateLevel": f.level},
		"signature": map[string]any{
			"value": base64.StdEncoding.EncodeToString(sig), "serverRandom": serverRandom, "userChallenge": userChallenge,
			"flowType": f.flow, "signatureAlgorithm": f.alg, "signatureAlgorithmParameters": params,
		},
		"person": map[string]any{"firstName": "Болд", "lastName": "Дорж", "civilId": f.civilID, "regNo": "ТТ90010111"},
	}
	if f.signedCallback != nil {
		answer["signature"].(map[string]any)["initialCallbackUrl"] = *f.signedCallback
	}
	return answer
}

func run(t *testing.T, f *fakeCA, trust *TrustStore, mode VerifyMode, level string, notification bool) (*SessionResult, error) {
	t.Helper()
	c := NewClient(f.start(t), "rp-uuid", "Gerege Nexus", "rp_sk_test", level, WithVerification(mode, trust))
	var err error
	if notification {
		_, err = c.Initiate(context.Background(), "100000000017", "Нэвтрэх", "")
	} else {
		_, err = c.QRInitiate(context.Background(), "Нэвтрэх", "", "")
	}
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	return c.Session(context.Background(), "s-1", 1000)
}

func good(t *testing.T, fc *fakeChain) *fakeCA {
	return &fakeCA{t: t, who: fc.citizen(t, "100000000017", false), level: "ADVANCED", alg: "rsassa-pss", flow: "QR", civilID: "100000000017"}
}

func TestAnApprovalThatVerifiesIsAVerifiedIdentity(t *testing.T) {
	fc := newFakeChain(t)
	for _, alg := range []string{"rsassa-pss", "sha256WithRSAEncryption", "ecdsa-with-SHA256"} {
		f := good(t, fc)
		f.alg = alg
		if alg == "ecdsa-with-SHA256" {
			f.who = fc.citizen(t, "100000000017", true)
		}
		res, err := run(t, f, fc.trust, VerifyEnforce, "", false)
		if err != nil {
			t.Fatalf("%s: %v", alg, err)
		}
		if res.State != StateComplete || res.Identity == nil || !res.Identity.Verified || res.Identity.CivilID != "100000000017" {
			t.Fatalf("%s: %+v", alg, res)
		}
	}
	// The initiate body carried the v3 interactions string and the challenge.
	f := good(t, fc)
	if _, err := run(t, f, fc.trust, VerifyEnforce, "", false); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(f.sent["interactions"].(string))
	if err != nil || !strings.Contains(string(raw), `"displayText60":"Нэвтрэх"`) {
		t.Fatalf("interactions were not sent as the base64 v3 string: %v %s", err, raw)
	}
	// Notification flow verifies with its own flowType.
	f = good(t, fc)
	f.flow = "Notification"
	if res, err := run(t, f, fc.trust, VerifyEnforce, "", true); err != nil || !res.Identity.Verified {
		t.Fatalf("notification: %+v %v", res, err)
	}
}

// A same-device sign-in — the link opened on the phone, with a callback to
// return to — is signed by the CA as App2App, from a mobile browser and from a
// native app alike. That verifies when a callback was sent, because the
// callback is what made the session a same-device one. Without one the session
// was offered as a QR code only, and an App2App signature over it is refused.
func TestASameDeviceApprovalVerifiesOnlyWhenACallbackWasSent(t *testing.T) {
	fc := newFakeChain(t)
	start := func(callback string) (*SessionResult, error) {
		f := good(t, fc)
		f.flow = "App2App"
		c := NewClient(f.start(t), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithVerification(VerifyEnforce, fc.trust))
		if _, err := c.QRInitiate(context.Background(), "Нэвтрэх", callback, ""); err != nil {
			t.Fatalf("initiate: %v", err)
		}
		if got, _ := f.sent["initialCallbackUrl"].(string); got != callback {
			t.Fatalf("callback sent as %q, want %q", got, callback)
		}
		return c.Session(context.Background(), "s-1", 1000)
	}
	res, err := start("https://nexus.gerege.net/auth/eid/callback?retScheme=googlechromes")
	if err != nil || !res.Identity.Verified {
		t.Fatalf("an App2App approval of a session started with a callback: %+v %v", res, err)
	}
	if _, err := start(""); !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), `flowType "App2App" was not offered (QR)`) {
		t.Fatalf("an App2App approval of a QR-only session must be refused, got %v", err)
	}
}

func TestEachWayAnApprovalCanLieIsRefused(t *testing.T) {
	fc := newFakeChain(t)
	other := newFakeChain(t)
	cases := []struct {
		name  string
		setup func(f *fakeCA)
		trust *TrustStore
		level string
		notif bool
		want  string
	}{
		{name: "signature over a different payload", setup: func(f *fakeCA) { f.tamper = func(p []byte) []byte { return append(p, '!') } }, want: "does not verify"},
		{name: "certificate from a CA this platform does not trust", setup: func(f *fakeCA) { f.who = other.citizen(t, "100000000017", false) }, want: "does not chain"},
		{name: "certificate level below the one asked for", level: "QUALIFIED", want: "below the requested"},
		{name: "person block names somebody else", setup: func(f *fakeCA) { f.civilID = "999999999999" }, want: "not the certificate's subject"},
		{name: "person block without a civil id", setup: func(f *fakeCA) { f.civilID = "" }, want: "civil id to bind"},
		{name: "certificate without a PNOMN serial", setup: func(f *fakeCA) {
			k, _ := rsa.GenerateKey(rand.Reader, 2048)
			f.who = &citizen{key: k, cert: issue(t, fc.issuing, fc.issKey, &k.PublicKey, pkix.Name{CommonName: "Болд"}, false, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})}
		}, want: "civil id to bind"},
		{name: "foreigner's certificate", setup: func(f *fakeCA) {
			k, _ := rsa.GenerateKey(rand.Reader, 2048)
			f.who = &citizen{key: k, cert: issue(t, fc.issuing, fc.issKey, &k.PublicKey, pkix.Name{SerialNumber: "PNOUS-X1234567"}, false, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})}
			f.civilID = "X1234567"
		}, want: "no Mongolian civil id"},
		{name: "flow type that was never offered", setup: func(f *fakeCA) { f.flow = "Notification" }, want: "was not offered"},
		{name: "unknown algorithm", setup: func(f *fakeCA) { f.alg = "md5WithRSAEncryption" }, want: "unknown signature algorithm"},
		{name: "certificate without clientAuth", setup: func(f *fakeCA) {
			k, _ := rsa.GenerateKey(rand.Reader, 2048)
			f.who = &citizen{key: k, cert: issue(t, fc.issuing, fc.issKey, &k.PublicKey, pkix.Name{SerialNumber: "PNOMN-100000000017"}, false, []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection})}
		}, want: "does not chain"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := good(t, fc)
			if tc.setup != nil {
				tc.setup(f)
			}
			trust := tc.trust
			if trust == nil {
				trust = fc.trust
			}
			_, err := run(t, f, trust, VerifyEnforce, tc.level, tc.notif)
			if !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected refusal containing %q, got %v", tc.want, err)
			}
		})
	}
}

// Only the citizen issuer (04) may sign a citizen in. The Organization
// Issuing CA (05) chains to the same root and issues clientAuth certificates
// too; one of those carrying a PNOMN serial must still be refused, as must a
// certificate under an anchor that is trusted but issues no citizens (what a
// retired self-signed issuing CA would be if it came back into the store).
func TestOnlyACitizenIssuerSignsACitizenIn(t *testing.T) {
	fc := newFakeChain(t)
	orgKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	org := issue(t, fc.root, fc.rootKey, &orgKey.PublicKey, pkix.Name{CommonName: "Test Organization Issuing CA"}, true, nil)
	fc.trust.Intermediates.AddCert(org)
	fc.trust.Links++

	fromOrg := func() *citizen {
		k, _ := rsa.GenerateKey(rand.Reader, 2048)
		subject := pkix.Name{CommonName: "Болд", SerialNumber: "PNOMN-100000000017"}
		return &citizen{key: k, cert: issue(t, org, orgKey, &k.PublicKey, subject, false, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})}
	}

	// 04: admitted.
	if res, err := run(t, good(t, fc), fc.trust, VerifyEnforce, "", false); err != nil || !res.Identity.Verified {
		t.Fatalf("a certificate from the citizen issuer: %+v %v", res, err)
	}
	// 05 with a PNOMN serial: chains, clientAuth, signs — refused on its issuer.
	f := good(t, fc)
	f.who = fromOrg()
	if _, err := run(t, f, fc.trust, VerifyEnforce, "", false); !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), `"Test Organization Issuing CA" is not a citizen sign-in CA`) {
		t.Fatalf("an organisation CA's certificate must be refused, got %v", err)
	}
	// A second, self-signed anchor that issues directly: trusted, not a citizen issuer.
	legacyKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	legacy := selfSigned(t, legacyKey, "Test Legacy Issuing CA", true)
	fc.trust.Roots.AddCert(legacy)
	fc.trust.Anchors++
	f = good(t, fc)
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	f.who = &citizen{key: k, cert: issue(t, legacy, legacyKey, &k.PublicKey, pkix.Name{SerialNumber: "PNOMN-100000000017"}, false, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})}
	if _, err := run(t, f, fc.trust, VerifyEnforce, "", false); !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), "not a citizen sign-in CA") {
		t.Fatalf("a certificate under a non-citizen anchor must be refused, got %v", err)
	}
	// An empty allowlist admits nobody.
	saved := fc.trust.CitizenIssuers
	fc.trust.CitizenIssuers = nil
	if _, err := run(t, good(t, fc), fc.trust, VerifyEnforce, "", false); !errors.Is(err, ErrNotVerified) {
		t.Fatalf("an empty citizen-issuer allowlist must admit nobody, got %v", err)
	}
	fc.trust.CitizenIssuers = saved

	// The override (EID_CITIZEN_ISSUER_SKIS) admits a staging issuer, written
	// the way openssl prints it, and replaces the default.
	if err := fc.trust.SetCitizenIssuers(" " + colonHex(org.SubjectKeyId) + " ,"); err != nil {
		t.Fatal(err)
	}
	f = good(t, fc)
	f.who = fromOrg()
	if res, err := run(t, f, fc.trust, VerifyEnforce, "", false); err != nil || !res.Identity.Verified {
		t.Fatalf("an issuer named by the override must be admitted: %+v %v", res, err)
	}
	if _, err := run(t, good(t, fc), fc.trust, VerifyEnforce, "", false); !errors.Is(err, ErrNotVerified) {
		t.Fatalf("the override replaces the allowlist, got %v", err)
	}
	for _, bad := range []string{"", " , ", "zz", "b8a37f2c,not-hex"} {
		if err := fc.trust.SetCitizenIssuers(bad); err == nil {
			t.Errorf("%q must not be accepted as a citizen-issuer list", bad)
		}
	}
	if len(fc.trust.CitizenIssuers) != 1 {
		t.Fatalf("a rejected override must leave the allowlist as it was: %v", fc.trust.CitizenIssuers)
	}
}

func colonHex(b []byte) string {
	parts := make([]string, len(b))
	for i, x := range b {
		parts[i] = strings.ToUpper(hex.EncodeToString([]byte{x}))
	}
	return strings.Join(parts, ":")
}

func TestWarnModeAdmitsButDoesNotMarkVerified(t *testing.T) {
	fc := newFakeChain(t)
	f := good(t, fc)
	f.tamper = func(p []byte) []byte { return append(p, '!') }
	res, err := run(t, f, fc.trust, VerifyWarn, "", false)
	if err != nil || res.State != StateComplete || res.Identity.Verified {
		t.Fatalf("warn mode: %+v %v", res, err)
	}
	// Off: nothing is checked, nothing is marked.
	res, err = run(t, f, nil, VerifyOff, "", false)
	if err != nil || res.State != StateComplete || res.Identity.Verified {
		t.Fatalf("off mode: %+v %v", res, err)
	}
}

func TestASessionThisInstanceDidNotStartCannotBeVerified(t *testing.T) {
	fc := newFakeChain(t)
	f := good(t, fc)
	f.sent = map[string]any{"rpChallenge": "x", "relyingPartyName": "Gerege Nexus", "interactions": "e30="}
	c := NewClient(f.start(t), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithVerification(VerifyEnforce, fc.trust))
	// No initiate through this client: nothing on record for s-1.
	if _, err := c.Session(context.Background(), "s-1", 1000); !errors.Is(err, ErrNotVerified) || !strings.Contains(err.Error(), "no record") {
		t.Fatalf("expected 'no record' refusal, got %v", err)
	}
	// Two pages poll one session (the sign-in tab and the App2App callback
	// page): the record is not spent by the first COMPLETE, so the second poll
	// verifies the same answer rather than failing with "no record".
	f2 := good(t, fc)
	c2 := NewClient(f2.start(t), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithVerification(VerifyEnforce, fc.trust))
	if _, err := c2.QRInitiate(context.Background(), "x", "", ""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		res, err := c2.Session(context.Background(), "s-1", 1000)
		if err != nil || !res.Identity.Verified {
			t.Fatalf("poll %d of a completed session: %+v %v", i+1, res, err)
		}
	}
	// And the record does leave by age.
	ms := c2.(*client).store.(*memoryPending)
	ms.mu.Lock()
	aged := ms.records["s-1"]
	aged.expires = time.Now().Add(-time.Second)
	ms.records["s-1"] = aged
	ms.mu.Unlock()
	if _, err := c2.Session(context.Background(), "s-1", 1000); !errors.Is(err, ErrNotVerified) {
		t.Fatalf("an aged-out record must not verify: %v", err)
	}
}

func TestParseVerifyMode(t *testing.T) {
	for raw, want := range map[string]VerifyMode{"": VerifyWarn, "warn": VerifyWarn, "enforce": VerifyEnforce, "ON": VerifyEnforce, "off": VerifyOff, "0": VerifyOff} {
		if got, ok := ParseVerifyMode(raw); got != want || !ok {
			t.Errorf("%q → %s (%v), want %s", raw, got, ok, want)
		}
	}
	if got, ok := ParseVerifyMode("maybe"); got != VerifyWarn || ok {
		t.Errorf("unknown value must fall back to warn and say so: %s %v", got, ok)
	}
}

// flakyStore is a shared store that can be told to fail.
type flakyStore struct {
	*memoryPending
	failPut, failGet bool
}

func (s *flakyStore) Put(ctx context.Context, id string, record []byte, ttl time.Duration) error {
	if s.failPut {
		return errors.New("store down")
	}
	return s.memoryPending.Put(ctx, id, record, ttl)
}

func (s *flakyStore) Get(ctx context.Context, id string) ([]byte, error) {
	if s.failGet {
		return nil, errors.New("store down")
	}
	return s.memoryPending.Get(ctx, id)
}

// A sign-in still on somebody's phone survives the process that started it:
// with a shared store, a new client (a restart, or another instance) verifies
// the poll. A store that cannot be read is an error of its own — not "no
// record" — and one that cannot be written stops the initiate rather than
// starting a session nobody can verify.
func TestTheRecordOfWhatWasSentSurvivesARestart(t *testing.T) {
	fc := newFakeChain(t)
	f := good(t, fc)
	url := f.start(t)
	store := &flakyStore{memoryPending: newMemoryPending()}
	opts := []Option{WithVerification(VerifyEnforce, fc.trust), WithPendingStore(store)}
	first := NewClient(url, "rp-uuid", "Gerege Nexus", "rp_sk_test", "", opts...)
	if _, err := first.QRInitiate(context.Background(), "x", "", ""); err != nil {
		t.Fatal(err)
	}
	second := NewClient(url, "rp-uuid", "Gerege Nexus", "rp_sk_test", "", opts...)
	res, err := second.Session(context.Background(), "s-1", 1000)
	if err != nil || !res.Identity.Verified {
		t.Fatalf("a new process could not verify a session the old one started: %+v %v", res, err)
	}
	store.failGet = true
	if _, err := second.Session(context.Background(), "s-1", 1000); err == nil || errors.Is(err, ErrNotVerified) {
		t.Fatalf("an unreadable store must be an error of its own, got %v", err)
	}
	store.failGet, store.failPut = false, true
	if _, err := first.QRInitiate(context.Background(), "x", "", ""); err == nil {
		t.Fatal("an initiate whose record cannot be written must fail")
	}
}

// The same-device return's verifier is the preimage of the userChallenge the
// device signed: BASE64URL(SHA-256(verifier)), unpadded.
func TestUserChallengeMatchesOnlyItsOwnVerifier(t *testing.T) {
	const verifier = "dGhlLXZlcmlmaWVyLXRoZS1waG9uZS1nZW5lcmF0ZWQt"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	if !ValidUserChallengeVerifier(verifier) || !UserChallengeMatches(verifier, challenge) {
		t.Fatal("the verifier of a challenge must match it")
	}
	for _, c := range []struct{ verifier, challenge string }{
		{verifier + "x", challenge},
		{verifier, base64.URLEncoding.EncodeToString(sum[:])}, // padded
		{verifier, ""},
		{"", challenge},
	} {
		if UserChallengeMatches(c.verifier, c.challenge) {
			t.Errorf("%q matched %q", c.verifier, c.challenge)
		}
	}
	for _, bad := range []string{"", "short", "has space in it and is long", "plus+slash/equals=0123456789", strings.Repeat("a", 129)} {
		if ValidUserChallengeVerifier(bad) {
			t.Errorf("%q passed as a verifier", bad)
		}
	}
	// The poll carries the device's challenge through to the caller.
	fc := newFakeChain(t)
	res, err := run(t, good(t, fc), fc.trust, VerifyEnforce, "", false)
	if err != nil || res.Identity.UserChallenge != base64.RawURLEncoding.EncodeToString([]byte("abcdefghijklmnopqrstuvwxyz012345")) {
		t.Fatalf("user challenge not carried: %+v %v", res, err)
	}
}

// The CA reports the callback it signed over (signature.initialCallbackUrl,
// ca-eidmongolia-mn !191): empty for a v3 QR scan and a push with legacy links
// off, the RP's own for same-device and legacy links. It is taken when empty
// or byte-identical to what was sent; a same-device approval must carry ours;
// an absent field means the callback that was sent.
func TestTheSignedCallbackIsTheOneTheCASignedOverWithinLimits(t *testing.T) {
	fc := newFakeChain(t)
	const ours = "https://nexus.gerege.net/auth/eid/callback?retScheme=googlechromes"
	empty, other := "", "https://evil.example/auth/eid/callback"
	for _, tc := range []struct {
		name     string
		flow     string
		sent     string
		signed   *string
		verifies bool
	}{
		{"legacy CA, no field, QR with a callback", "QR", ours, nil, true},
		{"v3 QR signed over empty", "QR", ours, &empty, true},
		{"QR signed over our callback", "QR", ours, strPtr(ours), true},
		{"QR signed over another callback", "QR", ours, &other, false},
		{"QR without a callback, signed over one", "QR", "", strPtr(ours), false},
		{"Web2App signed over ours", "Web2App", ours, strPtr(ours), true},
		{"Web2App signed over empty", "Web2App", ours, &empty, false},
		{"App2App signed over another", "App2App", ours, &other, false},
	} {
		f := good(t, fc)
		f.flow, f.signedCallback = tc.flow, tc.signed
		c := NewClient(f.start(t), "rp-uuid", "Gerege Nexus", "rp_sk_test", "", WithVerification(VerifyEnforce, fc.trust))
		if _, err := c.QRInitiate(context.Background(), "Нэвтрэх", tc.sent, ""); err != nil {
			t.Fatalf("%s: initiate: %v", tc.name, err)
		}
		res, err := c.Session(context.Background(), "s-1", 1000)
		if tc.verifies && (err != nil || !res.Identity.Verified) {
			t.Errorf("%s: expected to verify, got %v", tc.name, err)
		}
		if !tc.verifies && !errors.Is(err, ErrNotVerified) {
			t.Errorf("%s: expected a refusal, got %v", tc.name, err)
		}
	}
	// A push with legacy links off is signed over an empty callback too.
	f := good(t, fc)
	f.flow, f.signedCallback = "Notification", &empty
	if res, err := run(t, f, fc.trust, VerifyEnforce, "", true); err != nil || !res.Identity.Verified {
		t.Fatalf("push over an empty callback: %+v %v", res, err)
	}
}

func strPtr(s string) *string { return &s }
