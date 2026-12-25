package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blocktest"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
)

func TestTheManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m catalog.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateManifest(m, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if m.ID != options().ID {
		t.Errorf("the manifest is of %s and the block is %s", m.ID, options().ID)
	}
}

func TestTheAPIIsDescribed(t *testing.T) {
	if err := newWorld(t).CheckOpenAPI(); err != nil {
		t.Error(err)
	}
}

const (
	bold     = "100000000001" // made up, as is everybody here
	saruul   = "100000000002"
	callback = "https://service.example.mn/signed?from=block"
)

type world struct {
	blocktest.Block
	t        *testing.T
	e        *esignature
	provider *testProvider
	key      string // may do everything
	client   blocksdk.Client

	mu       sync.Mutex
	messages []map[string]any // what the Messaging block was given
	answer   int              // and what it says
}

// newWorld is the block with its two neighbours: tokens of the Identity block
// are "token-" and the person's number.
func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, answer: http.StatusOK}
	var err error
	if w.provider, err = newTestProvider(0); err != nil {
		t.Fatal(err)
	}
	near := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer neighbours" {
			t.Errorf("%s was called without the key", r.URL.Path)
		}
		switch r.URL.Path {
		case "/oauth/introspect":
			id, ok := strings.CutPrefix(r.FormValue("token"), "token-")
			scope := "openid esignature"
			if other, found := strings.CutPrefix(id, "registries-"); found {
				scope, id = "openid registries", other
			}
			_ = json.NewEncoder(rw).Encode(map[string]any{"active": ok, "individual_id": id, "scope": scope})
		case "/v1/messages":
			var m map[string]any
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
				t.Error(err)
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			w.messages = append(w.messages, m)
			rw.WriteHeader(w.answer)
		default:
			t.Errorf("a neighbour was asked for %s", r.URL.Path)
		}
	}))
	t.Cleanup(near.Close)
	n := neighbour{near.URL, "neighbours", near.Client()}
	w.Block = blocktest.New(t, options(), func(b *blocksdk.Block) {
		w.e = setup(b, settings{provider: w.provider, keepDays: 30, identity: n, messaging: n})
	})
	w.client, w.key = w.Key(permSign, permCertificates, permVerify, permAudit)
	return w
}

// work does what the jobs do, until nothing waits.
func (w *world) work() {
	w.t.Helper()
	for range 6 {
		if err := w.e.follow(context.Background()); err != nil {
			w.t.Error(err)
		}
		if err := w.e.finishDue(context.Background()); err != nil {
			w.t.Error(err)
		}
	}
}

// working does it beside a call that answers when the person has.
func (w *world) working(call func()) {
	done, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
				w.work()
			}
		}
	}()
	call()
	close(done)
	<-stopped
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.DB().Exec(context.Background(), sql, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) count(sql string, args ...any) (n int) {
	w.t.Helper()
	if err := w.DB().QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// as calls for a person, by their token.
func (w *world) as(who string, status int, method, path string, body any) []byte {
	w.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		w.t.Fatal(err)
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+w.key)
	if who != "" {
		r.Header.Set(headerToken, "token-"+who)
	}
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, r)
	if rec.Code != status {
		w.t.Fatalf("%s %s answered %d %s, want %d", method, path, rec.Code, rec.Body, status)
	}
	return rec.Body.Bytes()
}

func (w *world) call(status int, method, path string, body, dst any) {
	w.t.Helper()
	raw := w.as("", status, method, path, body)
	if dst != nil {
		if err := json.Unmarshal(raw, dst); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *world) register(who, pseudonym string, more map[string]any) certificateAnswer {
	w.t.Helper()
	body := map[string]any{"CSR": "", "SCDType": "REMOTE_SCD_MOBILE", "SCDRemoteId": "", "SCDKeyId": 1, "pseudonym": pseudonym}
	for k, v := range more {
		body[k] = v
	}
	var a certificateAnswer
	w.working(func() {
		if err := json.Unmarshal(w.as(who, 200, "POST", "/v1/cert/create", body), &a); err != nil {
			w.t.Fatal(err)
		}
	})
	return a
}

// aPDF is a page with some text.
func aPDF(text string) []byte {
	stream := "BT /F1 18 Tf 72 720 Td (" + text + ") Tj ET"
	var b bytes.Buffer
	b.WriteString("%PDF-1.7\n")
	var at []int
	for n, o := range []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream), "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"} {
		at = append(at, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", n+1, o)
	}
	start := b.Len()
	b.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", start)
	return b.Bytes()
}

type checked struct {
	Valid      bool            `json:"valid"`
	Status     string          `json:"status"`
	Signatures []signatureView `json:"signatures"`
}

func (w *world) check(document []byte) (c checked) {
	w.t.Helper()
	w.call(200, "POST", "/v1/documents/verify", map[string]any{"document": document}, &c)
	return c
}

func (w *world) signDocument(body map[string]any) (v documentView) {
	w.t.Helper()
	w.call(201, "POST", "/v1/documents", body, &v)
	return v
}

func (w *world) document(id string) (v documentView) {
	w.t.Helper()
	w.call(200, "GET", "/v1/documents/"+id, nil, &v)
	return v
}

func TestAnotherSystemHasADocumentSignedAndChecksIt(t *testing.T) {
	w := newWorld(t)
	v := w.signDocument(map[string]any{"individualId": bold, "title": "Гэрээ", "document": aPDF("A contract"), "reason": "Зөвшөөрч байна"})
	if v.Status != "waiting" || v.Code != "47222" || v.ExpiresAt == nil {
		t.Errorf("a new request is %+v", v)
	}
	w.Do(409, "GET", "/v1/documents/"+v.ID+"/file", w.key, "")
	w.work()
	if v = w.document(v.ID); v.Status != "signed" || v.SignedAt == nil || !strings.HasPrefix(v.Certificate, "-----BEGIN CERTIFICATE") {
		t.Fatalf("the document is %+v", v)
	}
	if len(w.provider.asked) != 1 || w.provider.asked[0] != "A system: Гэрээ" {
		t.Errorf("the phone showed %q", w.provider.asked)
	}
	if w.provider.registered != 1 {
		t.Error("the authority was not told of the document")
	}
	res := w.Do(200, "GET", "/v1/documents/"+v.ID+"/file", w.key, "")
	first := res.Body.Bytes()
	if res.Header().Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(first, []byte("%PDF-")) {
		t.Fatalf("the file is %.20q", first)
	}
	c := w.check(first)
	if !c.Valid || len(c.Signatures) != 1 || c.Signatures[0].IndividualID != bold || c.Signatures[0].SignedAt == nil || !strings.HasPrefix(c.Signatures[0].Level, "PAdES-BASELINE-LT") {
		t.Fatalf("the check says %+v", c)
	}

	// A second person signs what the first has.
	second := w.signDocument(map[string]any{"individualId": saruul, "title": "Гэрээ", "document": first})
	w.work()
	both := w.Do(200, "GET", "/v1/documents/"+second.ID+"/file", w.key, "").Body.Bytes()
	if c := w.check(both); !c.Valid || len(c.Signatures) != 2 || c.Signatures[0].IndividualID+c.Signatures[1].IndividualID != bold+saruul {
		t.Errorf("the check of both says %+v", c)
	}

	// Another word in the contract, and it is not what they signed.
	forged := bytes.Replace(both, []byte("A contract"), []byte("B contract"), 1)
	if bytes.Equal(forged, both) {
		t.Fatal("the text is not in the document")
	}
	if c := w.check(forged); c.Valid || c.Status != "invalid" {
		t.Errorf("the check of a changed document says %+v", c)
	}

	// Nor when the word is laid over the old one, after what they signed.
	stream := "BT /F1 18 Tf 72 720 Td (B contract) Tj ET"
	over := bytes.Clone(both)
	at := len(over)
	over = fmt.Appendf(over, "4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(stream), stream)
	table, last := len(over), bytes.LastIndex(both, []byte("startxref"))
	over = fmt.Appendf(over, "xref\n4 1\n%010d 00000 n \ntrailer\n<< /Size 900 /Root 1 0 R /Prev %s >>\nstartxref\n%d\n%%%%EOF\n",
		at, bytes.Fields(both[last:])[1], table)
	if c := w.check(over); c.Valid || !slices.Contains(c.Signatures[1].Problems, "modified_after_signing") {
		t.Errorf("the check of a document with a page laid over says %+v", c)
	}

	// Nobody else's system sees it.
	_, other := w.Key(permSign)
	w.Do(404, "GET", "/v1/documents/"+v.ID, other, "")
	w.Do(404, "GET", "/v1/documents/"+v.ID+"/file", other, "")
}

func TestWhatCannotBeSignedRingsNoPhone(t *testing.T) {
	w := newWorld(t)
	good := map[string]any{"individualId": bold, "title": "Гэрээ", "document": aPDF("x")}
	for name, c := range map[string]struct {
		status int
		change map[string]any
	}{
		"not a PDF":          {422, map[string]any{"document": []byte("hello")}},
		"no person":          {400, map[string]any{"individualId": ""}},
		"two names":          {400, map[string]any{"pseudonym": "bold"}},
		"not a number":       {400, map[string]any{"individualId": "УБ00000000"}},
		"a long title":       {400, map[string]any{"title": strings.Repeat("я", 60)}},
		"a path":             {400, map[string]any{"title": "a/b"}},
		"no such pseudonym":  {404, map[string]any{"individualId": "", "pseudonym": "nobody"}},
		"another language":   {400, map[string]any{"language": "fr"}},
		"a stamp off a page": {422, map[string]any{"visible": map[string]any{"page": 9, "x": 1, "y": 1, "width": 200, "height": 60}}},
		"no certificate":     {422, map[string]any{"individualId": "100000000000"}},
		"a bad address":      {400, map[string]any{"notify": map[string]any{"channel": "pigeon", "address": "x"}}},
	} {
		body := map[string]any{}
		for k, v := range good {
			body[k] = v
		}
		for k, v := range c.change {
			body[k] = v
		}
		if body["individualId"] == "" {
			delete(body, "individualId")
		}
		t.Run(name, func(t *testing.T) {
			w.t = t
			w.call(c.status, "POST", "/v1/documents", body, nil)
		})
	}
	if n := w.count(`SELECT count(*) FROM requests`); n != 0 {
		t.Errorf("%d requests were made", n)
	}
}

func hashOf(text string) map[string]any {
	h := sha256.Sum256([]byte(text))
	return map[string]any{"format": "CAdES", "hash": base64.StdEncoding.EncodeToString(h[:]), "hashType": "SHA2-256", "dataToBeDisplayed": "Өргөдөл"}
}

func with(body map[string]any, k string, v any) map[string]any {
	body[k] = v
	return body
}

// signHash is GovStack's way: a token for the pseudonym, and a signature by it.
func (w *world) signHash(status int, pseudonym string, body map[string]any) (a struct {
	SignatureID string `json:"signatureId"`
	Nonce       string `json:"nonce"`
	State       string `json:"state"`
	Code        string `json:"code"`
}) {
	w.t.Helper()
	var token struct{ JWT string }
	w.call(200, "GET", "/v1/token/pseodonym/"+pseudonym, nil, &token)
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/v1/sign/pseudonym", bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+w.key)
	r.Header.Set(headerPseudonym, token.JWT)
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, r)
	if rec.Code != status {
		w.t.Fatalf("signing answered %d %s, want %d", rec.Code, rec.Body, status)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &a); err != nil {
		w.t.Fatal(err)
	}
	return a
}

func (w *world) verify(body map[string]any, s signatureAnswer) (c checked) {
	w.t.Helper()
	w.call(200, "POST", "/v1/signatures/verify", map[string]any{"hash": body["hash"], "hashType": body["hashType"], "signature": s.Signature,
		"certificate": s.Certificate, "signatureTimestamp": s.SignatureTimestamp}, &c)
	return c
}

func TestAPersonSignsAHashByPseudonym(t *testing.T) {
	w := newWorld(t)
	if a := w.register(bold, "Bold.B", nil); a.Status.Code != "OK" || a.Pseudonym != "bold.b" || a.CertificateID == "" || a.Certificate == "" {
		t.Fatalf("registering answered %+v", a)
	}
	body := with(with(hashOf("a"), "nonce", "n-1"), "state", "s-1")
	a := w.signHash(200, "bold.b", body)
	if a.Nonce != "n-1" || a.State != "s-1" || len(a.SignatureID) != 64 {
		t.Fatalf("signing answered %+v", a)
	}
	w.Do(404, "GET", "/v1/sign/response/"+a.SignatureID, w.key, "") // not yet
	w.work()
	var got signatureAnswer
	w.call(200, "GET", "/v1/sign/response/"+a.SignatureID, nil, &got)
	if got.Status.Code != "OK" || got.SignatureTimestamp == "" {
		t.Fatalf("the signature is %+v", got)
	}
	if c := w.verify(body, got); !c.Valid || c.Signatures[0].IndividualID != bold || c.Signatures[0].SignedAt == nil {
		t.Errorf("the check says %+v", c)
	}
	if c := w.verify(hashOf("b"), got); c.Valid {
		t.Error("the signature is good for another hash")
	}
	// The key that signs is the person's own, and any library can check it.
	block, _ := pem.Decode([]byte(got.Certificate))
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	signature, _ := base64.StdEncoding.DecodeString(got.Signature)
	if err := c.CheckSignature(x509.SHA256WithRSA, []byte("a"), signature); err != nil {
		t.Error(err)
	}
	if a := w.signHash(400, "bold.b", body); a.Code != "NONCE_USED" {
		t.Errorf("a nonce used twice gives %+v", a)
	}

	// SHA-512 is among what a key signs.
	long := sha512.Sum512([]byte("a"))
	body = with(with(hashOf("a"), "hash", base64.StdEncoding.EncodeToString(long[:])), "hashType", "SHA2-512")
	a = w.signHash(200, "bold.b", body)
	w.work()
	w.call(200, "GET", "/v1/sign/response/"+a.SignatureID, nil, &got)
	if c := w.verify(body, got); !c.Valid {
		t.Errorf("the check of SHA2-512 says %+v", c)
	}
	_, other := w.Key(permSign)
	w.Do(404, "GET", "/v1/sign/response/"+a.SignatureID, other, "")
}

func TestATokenIsOneClientsForTenMinutes(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "bold", nil)
	w.Do(404, "GET", "/v1/token/pseodonym/nobody", w.key, "")
	sign := func(key ed25519.PrivateKey, audience string, until time.Time) string {
		s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: key}, nil)
		if err != nil {
			t.Fatal(err)
		}
		token, err := jwt.Signed(s).Claims(jwt.Claims{Subject: "bold", Audience: jwt.Audience{audience}, Expiry: jwt.NewNumericDate(until)}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	_, forger, _ := ed25519.GenerateKey(nil)
	soon := time.Now().Add(time.Minute)
	for name, token := range map[string]string{"forged": sign(forger, w.client.ID, soon), "another client's": sign(w.e.SigningKey(), "another", soon),
		"old": sign(w.e.SigningKey(), w.client.ID, time.Now().Add(-time.Second)), "not one": "x"} {
		raw, _ := json.Marshal(hashOf("a"))
		r := httptest.NewRequest("POST", "/v1/sign/pseudonym", bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+w.key)
		r.Header.Set(headerPseudonym, token)
		rec := httptest.NewRecorder()
		if w.Router.ServeHTTP(rec, r); rec.Code != 400 {
			t.Errorf("a token that is %s gives %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestAHashThatNobodyCanSignIsRefused(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "bold", nil)
	for name, body := range map[string]map[string]any{
		"SHA-3":            with(hashOf("a"), "hashType", "SHA3-256"),
		"a short hash":     with(hashOf("a"), "hash", "YWJj"),
		"an unknown kind":  with(hashOf("a"), "format", "PGP"),
		"nothing to show":  with(hashOf("a"), "dataToBeDisplayed", " "),
		"too much to show": with(hashOf("a"), "dataToBeDisplayed", strings.Repeat("a", 60)),
	} {
		t.Run(name, func(t *testing.T) { w.t = t; w.signHash(400, "bold", body) })
	}
}

func TestSomebodyWithoutAPseudonymSignsOnce(t *testing.T) {
	w := newWorld(t)
	body := hashOf("a")
	var got signatureAnswer
	w.working(func() {
		if err := json.Unmarshal(w.as(saruul, 200, "POST", "/v1/sign/onetime", body), &got); err != nil {
			t.Fatal(err)
		}
	})
	if c := w.verify(body, got); got.Status.Code != "OK" || !c.Valid || c.Signatures[0].IndividualID != saruul {
		t.Errorf("the signature is %+v and the check says %+v", got, c)
	}
	if n := w.count(`SELECT count(*) FROM people`); n != 0 {
		t.Error("the person was registered")
	}
	w.as("", 401, "POST", "/v1/sign/onetime", body)
	w.as("registries-"+saruul, 401, "POST", "/v1/sign/onetime", body) // agreed to something else
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/v1/sign/onetime", bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+w.key)
	r.Header.Set(headerToken, "forged")
	rec := httptest.NewRecorder()
	if w.Router.ServeHTTP(rec, r); rec.Code != 401 {
		t.Errorf("a forged token gives %d", rec.Code)
	}
}

func TestAPersonRulesTheirCertificates(t *testing.T) {
	w := newWorld(t)
	a := w.register(bold, "bold", nil)
	list := func(who, filter string) (all []certificateAnswer) {
		if err := json.Unmarshal(w.as(who, 200, "GET", "/v1/cert/list?filter="+filter, nil), &all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	if all := list(bold, "ALL"); len(all) != 1 || all[0].Status.Code != "ACTIVE" || all[0].CertificateID != a.CertificateID {
		t.Fatalf("the list is %+v", all)
	}
	if all := list(saruul, "ALL"); len(all) != 0 {
		t.Errorf("somebody else sees %+v", all)
	}
	change := func(who string, status int, code string) {
		t.Helper()
		w.as(who, status, "PATCH", "/v1/cert/"+a.CertificateID, map[string]any{"requestTimestamp": "", "status": govStatus{code, "утсаа гээсэн"}})
	}
	change(saruul, 404, "REVOKE")
	change(bold, 422, "ACTIVATE")
	change(bold, 400, "EXPIRE")
	change(bold, 200, "SUSPEND")
	if all := list(bold, "SUSPENDED"); len(all) != 1 || !strings.Contains(all[0].Status.Message, "утсаа гээсэн") {
		t.Errorf("the suspended are %+v", all)
	}
	w.Do(404, "GET", "/v1/token/pseodonym/bold", w.key, "") // nothing to sign with
	change(bold, 200, "ACTIVATE")
	w.Do(200, "GET", "/v1/token/pseodonym/bold", w.key, "")

	// The authority's word counts too, and at once.
	w.provider.mu.Lock()
	serial := w.provider.people[bold].SerialNumber.String()
	w.provider.ended[serial] = true
	w.provider.mu.Unlock()
	if all := list(bold, "REVOKED"); len(all) != 1 {
		t.Errorf("the revoked are %+v", all)
	}
	id := w.signHash(200, "bold", hashOf("a")).SignatureID
	w.work()
	var got signatureAnswer
	if w.call(200, "GET", "/v1/sign/response/"+id, nil, &got); got.Status.Code != "ERROR" || got.Signature != "" {
		t.Errorf("a revoked certificate signed: %+v", got)
	}
	doc := w.signDocument(map[string]any{"pseudonym": "bold", "title": "Гэрээ", "document": aPDF("x")})
	if w.work(); w.document(doc.ID).Status != "failed" {
		t.Errorf("a revoked certificate signed a document: %+v", w.document(doc.ID))
	}
	w.provider.mu.Lock()
	delete(w.provider.ended, serial)
	w.provider.mu.Unlock()

	change(bold, 200, "REVOKE")
	change(bold, 422, "ACTIVATE")
	if a := w.register(bold, "bold", nil); a.Status.Code != "ERROR" {
		t.Errorf("a certificate that was revoked here came back: %+v", a)
	}
	w.as("", 401, "GET", "/v1/cert/list", nil)
	w.as(bold, 400, "GET", "/v1/cert/list?filter=OLD", nil)
}

func TestACertificateThatWasEndedHereSignsNothing(t *testing.T) {
	for _, code := range []string{"SUSPEND", "REVOKE"} {
		t.Run(code, func(t *testing.T) {
			w := newWorld(t)
			a := w.register(bold, "bold", nil)
			change := func(code string) {
				t.Helper()
				w.as(bold, 200, "PATCH", "/v1/cert/"+a.CertificateID, map[string]any{"requestTimestamp": "", "status": govStatus{code, "утсаа гээсэн"}})
			}
			body := map[string]any{"individualId": bold, "title": "Гэрээ", "document": aPDF("x")}
			once := func() (got signatureAnswer) {
				t.Helper()
				w.working(func() {
					if err := json.Unmarshal(w.as(bold, 200, "POST", "/v1/sign/onetime", hashOf("a")), &got); err != nil {
						t.Fatal(err)
					}
				})
				return got
			}
			// Ended while the phone waits for the PIN.
			before, hash := w.signDocument(body), w.signHash(200, "bold", hashOf("a")).SignatureID
			change(code)
			w.work()
			if v := w.document(before.ID); v.Status != "failed" || !strings.Contains(v.Message, "here") {
				t.Errorf("a document that waited is %+v", v)
			}
			var got signatureAnswer
			if w.call(200, "GET", "/v1/sign/response/"+hash, nil, &got); got.Status.Code != "ERROR" || got.Signature != "" {
				t.Errorf("a hash that waited is %+v", got)
			}
			// And afterwards, when the phone gives the same one again.
			rang := len(w.provider.asked)
			doc := w.signDocument(body)
			if w.work(); w.document(doc.ID).Status != "failed" {
				t.Errorf("a document is %+v", w.document(doc.ID))
			}
			if got := once(); got.Status.Code != "ERROR" || got.Signature != "" {
				t.Errorf("a hash is %+v", got)
			}
			if len(w.provider.asked) != rang {
				t.Error("the person was asked for the PIN")
			}
			// Another certificate of the person's signs, as does one put back.
			if code == "SUSPEND" {
				change("ACTIVATE")
			} else {
				w.provider.mu.Lock()
				delete(w.provider.people, bold)
				w.provider.mu.Unlock()
			}
			if got := once(); got.Status.Code != "OK" {
				t.Errorf("a good certificate gives %+v", got)
			}
		})
	}
}

func TestAPseudonymIsOnePersons(t *testing.T) {
	w := newWorld(t)
	first := w.register(bold, "bold", nil)
	if a := w.register(saruul, "BOLD", nil); a.Status.Code != "ERROR" {
		t.Errorf("a pseudonym was given twice: %+v", a)
	}
	if a := w.register(saruul, "", nil); a.Status.Code != "OK" || !strings.HasPrefix(a.Pseudonym, "u-") {
		t.Errorf("without a pseudonym: %+v", a)
	}
	// Again, under another name: the same certificate.
	if a := w.register(bold, "bold2", nil); a.CertificateID != first.CertificateID || a.Pseudonym != "bold2" {
		t.Errorf("again: %+v", a)
	}
	w.as(bold, 400, "POST", "/v1/cert/create", map[string]any{"pseudonym": "a b"})
	w.as(bold, 422, "POST", "/v1/cert/create", map[string]any{"CSR": "-----BEGIN"})
}

func TestAPseudonymThatWasGivenUpIsNobodyElses(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "bold", nil)
	var token struct{ JWT string }
	w.call(200, "GET", "/v1/token/pseodonym/bold", nil, &token)
	if a := w.register(bold, "bold2", nil); a.Status.Code != "OK" {
		t.Fatalf("a new name: %+v", a)
	}
	for _, name := range []string{"bold", "bold2"} {
		if a := w.register(saruul, name, nil); a.Status.Code != "ERROR" || a.Status.Message != errTaken.Error() {
			t.Errorf("%s was given to somebody else: %+v", name, a)
		}
	}
	if n := w.count(`SELECT count(*) FROM requests WHERE kind = 'certificate'`); n != 2 {
		t.Errorf("%d phones rang", n) // Saruul's did not
	}
	// It names nobody now, and a token that was made for it does not either.
	w.Do(404, "GET", "/v1/token/pseodonym/bold", w.key, "")
	raw, _ := json.Marshal(hashOf("a"))
	r := httptest.NewRequest("POST", "/v1/sign/pseudonym", bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+w.key)
	r.Header.Set(headerPseudonym, token.JWT)
	rec := httptest.NewRecorder()
	if w.Router.ServeHTTP(rec, r); rec.Code != 404 {
		t.Errorf("the old token gives %d %s", rec.Code, rec.Body)
	}
	// Whose it was may take it back, and go on.
	for _, name := range []string{"bold", "bold2", "bold"} {
		if a := w.register(bold, name, nil); a.Status.Code != "OK" || a.Pseudonym != name {
			t.Errorf("back to %s: %+v", name, a)
		}
	}
	if a := w.register(saruul, "saruul", nil); a.Status.Code != "OK" {
		t.Errorf("a free name: %+v", a)
	}
}

func TestAPseudonymGivenUpMeanwhileIsNobodyElses(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "bold", nil)
	// As when the name was looked up just before Bold gave it up.
	q := &request{kind: kindCertificate, signatureType: withDevice, order: order{Individual: saruul, Pseudonym: "bold"}}
	w.register(bold, "bold2", nil)
	if err := w.e.start(context.Background(), w.client, q, nil, nil); err != nil {
		t.Fatal(err)
	}
	w.work()
	if q, err := w.e.requestBy(context.Background(), `id = $1`, q.id); err != nil || q.status != "failed" || q.message != errTaken.Error() {
		t.Errorf("%+v %v", q, err)
	}
	if n := w.count(`SELECT count(*) FROM people`); n != 1 {
		t.Errorf("%d people are registered", n)
	}
}

func TestTheAuthoritysOutageCostsNoSignature(t *testing.T) {
	w := newWorld(t)
	down := func(yes bool) {
		w.provider.mu.Lock()
		w.provider.stampDown = yes
		w.provider.mu.Unlock()
	}
	down(true)
	doc := w.signDocument(map[string]any{"individualId": bold, "title": "Гэрээ", "document": aPDF("x")})
	w.work()
	if v := w.document(doc.ID); v.Status != "finishing" || v.Code != "" {
		t.Fatalf("without time stamps the document is %+v", v)
	}
	down(false)
	w.exec(`UPDATE requests SET next_at = now()`)
	w.work()
	if v := w.document(doc.ID); v.Status != "signed" {
		t.Errorf("afterwards it is %+v", v)
	}
	if len(w.provider.asked) != 1 {
		t.Errorf("the person was asked %d times", len(w.provider.asked))
	}
	// It is not tried for ever.
	down(true)
	doc = w.signDocument(map[string]any{"individualId": bold, "title": "Гэрээ", "document": aPDF("x")})
	w.work()
	w.exec(`UPDATE requests SET next_at = now(), expires_at = now() - interval '1 second' WHERE status = 'waiting'`)
	if w.work(); w.document(doc.ID).Status != "failed" {
		t.Errorf("a day later it is %+v", w.document(doc.ID))
	}
}

func (p *testProvider) say(o outcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.says = o
}

func TestWhoDoesNotSignIsNotAskedForEver(t *testing.T) {
	w := newWorld(t)
	body := map[string]any{"individualId": bold, "title": "Гэрээ", "document": aPDF("x")}
	for n, says := range []outcome{refused, expired, refused, waiting, waiting} {
		w.provider.say(says)
		doc := w.signDocument(body)
		w.work()
		if want := []string{"refused", "expired", "refused", "waiting", "waiting"}[n]; w.document(doc.ID).Status != want {
			t.Errorf("the document is %+v, want %s", w.document(doc.ID), want)
		}
	}
	w.call(429, "POST", "/v1/documents", body, nil)
	w.call(201, "POST", "/v1/documents", with(body, "individualId", saruul), nil)
	w.exec(`UPDATE requests SET expires_at = now() - interval '1 second', next_at = now()`)
	w.work()
	if n := w.count(`SELECT count(*) FROM requests WHERE status = 'waiting'`); n != 0 {
		t.Errorf("%d requests wait after their time", n)
	}
}

// ringing is a provider that takes its time to reach a phone.
type ringing struct {
	*testProvider
	while func(context.Context) error // what happens meanwhile
}

func (p ringing) ask(ctx context.Context, h holder, digest []byte, hash crypto.Hash, text, title string) (begun, error) {
	b, err := p.testProvider.ask(ctx, h, digest, hash, text, title)
	return b, errors.Join(err, p.while(ctx))
}

// page is a world where bold has a pseudonym and the system an address to come
// back to; post is what the page sends, from anybody's browser.
func (w *world) page() (post func(ctx context.Context, nonce, pseudonym string) (int, pageStatus)) {
	w.t.Helper()
	w.register(bold, "bold", nil)
	w.call(204, "POST", "/v1/callbacks", map[string]string{"url": callback}, nil)
	return func(ctx context.Context, nonce, pseudonym string) (int, pageStatus) {
		body, _ := json.Marshal(with(with(with(hashOf("a"), "nonce", nonce), "callbackUrl", callback), "pseudonym", pseudonym))
		r := httptest.NewRequestWithContext(ctx, "POST", "/v1/sign/interactivePseudonym/start", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		w.Router.ServeHTTP(rec, r)
		var s pageStatus
		_ = json.Unmarshal(rec.Body.Bytes(), &s) // or an error, which has a status
		return rec.Code, s
	}
}

func TestAsksAtTheSameTimeAreCounted(t *testing.T) {
	for name, nonce := range map[string]func(int) string{"with one nonce": func(int) string { return "n" }, "with others": strconv.Itoa} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			post := w.page()
			w.provider.say(waiting)
			w.e.provider = ringing{w.provider, func(context.Context) error { time.Sleep(100 * time.Millisecond); return nil }}
			var all sync.WaitGroup
			for n := range 3 * asksInTenMinutes {
				all.Go(func() { post(context.Background(), nonce(n), "bold") })
			}
			all.Wait()
			want := asksInTenMinutes
			if nonce(1) == nonce(2) {
				want = 1
			}
			if n := w.count(`SELECT count(*) FROM requests WHERE kind = 'hash'`); len(w.provider.asked) != want || n != want {
				t.Errorf("the phone rang %d times, and %d were counted", len(w.provider.asked), n)
			}
		})
	}
}

func TestAnAskThatFailsLeavesNothing(t *testing.T) {
	w := newWorld(t)
	post := w.page()
	w.provider.say(waiting)
	w.e.provider = ringing{w.provider, func(context.Context) error {
		if n := w.DB().Stat().AcquiredConns(); n != 0 {
			t.Errorf("%d connections wait for the provider", n)
		}
		if err := w.e.follow(context.Background()); err != nil { // the job goes on meanwhile
			t.Error(err)
		}
		return errors.New("eidmongolia.mn is down")
	}}
	for range asksInTenMinutes + 1 {
		if code, _ := post(context.Background(), "n", "bold"); code != 500 {
			t.Errorf("answered %d", code)
		}
	}
	if n := w.count(`SELECT count(*) FROM requests WHERE kind = 'hash'`) + w.count(`SELECT count(*) FROM block_audit WHERE action = 'hash.request'`); n != 0 {
		t.Errorf("%d rows are left", n)
	}
	// Whoever goes away while the phone rings has rung it.
	for n := range asksInTenMinutes + 1 {
		ctx, leave := context.WithCancel(context.Background())
		w.provider.asked = nil
		w.e.provider = ringing{w.provider, func(ctx context.Context) error { leave(); return ctx.Err() }}
		post(ctx, strconv.Itoa(n), "bold")
		if rang := len(w.provider.asked); rang != 1 && n < asksInTenMinutes || rang != 0 && n == asksInTenMinutes {
			t.Errorf("ask %d rang %d times", n, rang)
		}
	}
	// The person can sign all the same.
	w.e.provider = w.provider
	w.provider.say(approved)
	w.work()
	if n := w.count(`SELECT count(*) FROM requests WHERE kind = 'hash' AND status = 'signed'`); n != asksInTenMinutes {
		t.Errorf("%d were signed", n)
	}
}

// swapped is a provider whose phone gives somebody else's certificate.
type swapped struct{ *testProvider }

func (p swapped) choose(ctx context.Context, _ string) (begun, error) {
	return p.testProvider.choose(ctx, saruul)
}

func TestSomebodyElsesCertificateIsNotTaken(t *testing.T) {
	w := newWorld(t)
	w.e.provider = swapped{w.provider}
	doc := w.signDocument(map[string]any{"individualId": bold, "title": "Гэрээ", "document": aPDF("x")})
	if w.work(); w.document(doc.ID).Status != "refused" {
		t.Errorf("the document is %+v", w.document(doc.ID))
	}
	if len(w.provider.asked) != 0 {
		t.Error("the other person was asked to sign")
	}
}

func interactiveURL(body map[string]any) string {
	q := url.Values{}
	for k, v := range body {
		q.Set(k, v.(string))
	}
	return "/v1/sign/interactivePseudonym?" + q.Encode()
}

func TestAPersonWritesTheirPseudonymOnThePage(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "bold", nil)
	body := with(with(hashOf("a"), "nonce", "n1"), "state", "s&1")
	w.call(422, "POST", "/v1/sign/pseudonym", body, nil) // nowhere to come back to
	w.call(204, "POST", "/v1/callbacks", map[string]string{"url": callback}, nil)
	raw, _ := json.Marshal(body)
	to := w.Do(302, "POST", "/v1/sign/pseudonym", w.key, string(raw)).Header().Get("Location")
	page := w.Do(200, "GET", to, "", "")
	for _, want := range []string{"A system", "service.example.mn", "Өргөдөл", "Гарын үсэг зурах"} {
		if !strings.Contains(page.Body.String(), want) {
			t.Errorf("the page has no %q", want)
		}
	}
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("the page's policy is %q", csp)
	}
	if !strings.Contains(w.Do(200, "GET", to+"&lang=en", "", "").Body.String(), "asks for your signature") {
		t.Error("the page has no English")
	}
	body["callbackUrl"] = callback
	start := func(status int, who string) (s pageStatus) {
		t.Helper()
		raw, _ := json.Marshal(with(body, "pseudonym", who))
		if err := json.Unmarshal(w.Do(status, "POST", "/v1/sign/interactivePseudonym/start", "", string(raw)).Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	status := func(s pageStatus) (now pageStatus) {
		t.Helper()
		if err := json.Unmarshal(w.Do(200, "POST", "/v1/sign/interactivePseudonym/status", "", `{"signatureId":"`+s.SignatureID+`"}`).Body.Bytes(), &now); err != nil {
			t.Fatal(err)
		}
		return now
	}
	// Whether somebody has a pseudonym is nobody's business.
	body["nonce"] = "n0"
	nobody := start(201, "nobody")
	w.work()
	if s := status(nobody); s.Status != "waiting" || len(s.Code) != 5 || s.Goto != "" {
		t.Errorf("for an unknown pseudonym the page has %+v", s)
	}
	body["nonce"] = "n1"
	s := start(201, "Bold")
	if s.Status != "waiting" || s.Code != "47222" {
		t.Errorf("the page has %+v", s)
	}
	w.work()
	u, err := url.Parse(status(s).Goto)
	if err != nil {
		t.Fatal(err)
	}
	if q := u.Query(); u.Host != "service.example.mn" || q.Get("from") != "block" || q.Get("signatureId") != s.SignatureID || q.Get("nonce") != "n1" || q.Get("state") != "s&1" {
		t.Errorf("the person goes back to %s", u)
	}
	w.Do(200, "GET", "/v1/sign/response/"+s.SignatureID, w.key, "")

	// Nobody is sent anywhere else.
	body["callbackUrl"] = "https://evil.example/"
	w.Do(400, "GET", interactiveURL(body), "", "")
	start(400, "bold")
	w.call(204, "POST", "/v1/callbacks/remove", map[string]string{"url": callback}, nil)
	w.Do(400, "GET", to, "", "")
}

func TestAPseudonymThatIsNobodysLooksLikeAnother(t *testing.T) {
	w := newWorld(t)
	post := w.page()
	_, real := newFakeEID(t)
	for name, p := range map[string]provider{"eidmongolia.mn": real, "the test provider": w.provider} {
		w.e.provider = p
		_, theirs := post(context.Background(), "", "bold")
		most := ""
		for n := range 40 {
			_, made := post(context.Background(), "", fmt.Sprint("nobody", len(name), "-", n))
			if made.Status != theirs.Status || len(made.Code) != len(theirs.Code) {
				t.Errorf("%s: %+v and %+v", name, theirs, made)
			}
			most = max(most, made.Code)
		}
		if most <= "65535" {
			t.Errorf("%s: of 40 codes that were made up the greatest is %s", name, most)
		}
	}
	if n := w.count(`SELECT count(DISTINCT round(extract(epoch FROM expires_at - created_at) / 10)) FROM requests WHERE kind = 'hash'`); n != 1 {
		t.Errorf("they run out after %d different times", n)
	}
}

func TestAHashThatAKeyCannotSignCountsForItsPerson(t *testing.T) {
	w := newWorld(t)
	w.page()
	// Bold's key is on an elliptic curve, and signs SHA2-256 only.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := w.DB().QueryRow(context.Background(), `SELECT id FROM certificates`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	sealed, err := w.e.sealJSON(holder{Certificate: der, Device: bold}, "certificate:"+id)
	if err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE certificates SET sealed = $1`, sealed)
	long := sha512.Sum512([]byte("a"))
	for _, who := range []string{"bold", "nobody"} {
		body := with(with(hashOf("a"), "callbackUrl", callback), "pseudonym", who)
		start := func(status int) {
			t.Helper()
			raw, _ := json.Marshal(body)
			w.Do(status, "POST", "/v1/sign/interactivePseudonym/start", "", string(raw))
		}
		short := body["hash"]
		body["hash"], body["hashType"] = base64.StdEncoding.EncodeToString(long[:]), "SHA2-512"
		for range asksInTenMinutes {
			start(201)
		}
		body["hash"], body["hashType"] = short, "SHA2-256"
		start(429)
	}
	if len(w.provider.asked) != 0 {
		t.Errorf("the phone showed %q", w.provider.asked)
	}
}

func TestThePageDoesNotUseUpTheSystemsRequests(t *testing.T) {
	w := newWorld(t)
	post := w.page()
	limited := 0
	for n := range 200 {
		if code, _ := post(context.Background(), "", "nobody"+strconv.Itoa(n)); code == 429 {
			limited++
		}
	}
	if limited == 0 {
		t.Error("the page takes any number of requests")
	}
	w.Do(200, "GET", "/v1/callbacks", w.key, "")
}

func TestCallbacksAreHTTPSAndOneClients(t *testing.T) {
	w := newWorld(t)
	add := func(status int, u, key string) {
		t.Helper()
		w.Do(status, "POST", "/v1/callbacks", key, `{"url":"`+u+`"}`)
	}
	for _, u := range []string{"http://service.example.mn/", "javascript:alert(1)", "https://a:b@x.mn/", "https://x.mn/#a", "x", ""} {
		add(400, u, w.key)
	}
	add(204, callback, w.key)
	_, other := w.Key(permSign)
	add(409, callback, other)
	w.Do(404, "POST", "/v1/callbacks/remove", other, `{"url":"`+callback+`"}`)
	if got := w.Do(200, "GET", "/v1/callbacks", w.key, "").Body.String(); !strings.Contains(got, "service.example.mn") {
		t.Errorf("the callbacks are %s", got)
	}
}

func TestTheLogProvesWhatWasSigned(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "bold", nil)
	w.register(saruul, "saruul", nil)
	id := w.signHash(200, "bold", hashOf("a")).SignatureID
	w.work()
	w.provider.say(refused)
	w.signHash(200, "saruul", hashOf("b"))
	w.work()

	var mine, all []auditEntry
	if err := json.Unmarshal(w.as(bold, 200, "GET", "/v1/audit/log?start=2020-01-01", nil), &mine); err != nil {
		t.Fatal(err)
	}
	if len(mine) != 1 || mine[0].SignatureID != id || mine[0].SignatureType != "SCD" || mine[0].Status.Code != "OK" || mine[0].SignatureTimestamp == "" {
		t.Errorf("a person sees %+v", mine)
	}
	w.call(200, "GET", "/v1/audit/log", nil, &all)
	if len(all) != 2 || all[0].Status.Code != "ERROR" {
		t.Errorf("an auditor sees %+v", all)
	}
	w.call(200, "GET", "/v1/audit/log?end=2020-01-01", nil, &all)
	if len(all) != 0 {
		t.Errorf("before the block there were %+v", all)
	}
	_, signer := w.Key(permSign)
	w.Do(403, "GET", "/v1/audit/log", signer, "")

	// A line can be checked by anybody, without this block.
	var p struct{ Record, PreviousHash, Hash, Signature, PublicKey string }
	w.call(200, "GET", "/v1/audit/proof/"+id, nil, &p)
	inner := sha256.Sum256([]byte(p.Record))
	h := sha256.Sum256([]byte(p.PreviousHash + "\n" + hex.EncodeToString(inner[:])))
	block, _ := pem.Decode([]byte(p.PublicKey))
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	signature, _ := base64.StdEncoding.DecodeString(p.Signature)
	if hex.EncodeToString(h[:]) != p.Hash || !ed25519.Verify(key.(ed25519.PublicKey), []byte(p.Hash), signature) {
		t.Error("the proof does not hold")
	}

	type chain struct {
		Valid   bool
		Checked int
		Head    head
		Wrong   []wrongLine
	}
	look := func(query string) (c chain) { w.call(200, "GET", "/v1/audit/chain"+query, nil, &c); return c }
	before := look("")
	if !before.Valid || before.Checked != 4 {
		t.Errorf("the chain is %+v", before)
	}
	kept := fmt.Sprintf("?after=%d&hash=%s", before.Head.ID, before.Head.Hash)
	if c := look(kept); !c.Valid || c.Checked != 0 {
		t.Errorf("from its head the chain is %+v", c)
	}
	for _, sql := range []string{`UPDATE log SET hash = ''`, `DELETE FROM log`, `TRUNCATE log`} {
		if _, err := w.DB().Exec(context.Background(), sql); err == nil {
			t.Errorf("%s was done", sql)
		}
	}
	// Whoever owns the database can take the lock off, and is found out.
	w.exec(`ALTER TABLE log DISABLE TRIGGER ALL`)
	w.exec(`UPDATE log SET at = at - interval '1 day' WHERE id = 3`)
	if c := look(""); c.Valid || len(c.Wrong) != 1 || c.Wrong[0].ID != 3 {
		t.Errorf("a changed line gives %+v", c)
	}
	w.exec(`DELETE FROM log WHERE id = 3`)
	if c := look(""); c.Valid || len(c.Wrong) != 1 || c.Wrong[0].ID != 4 {
		t.Errorf("a line taken out gives %+v", c)
	}
	w.exec(`DELETE FROM log WHERE id = 4`)
	if c := look(kept); c.Valid {
		t.Errorf("an end cut off gives %+v", c)
	}
}

func TestPeopleAreToldWhatCameOfIt(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "bold", map[string]any{"notify": contact{"email", "bold@example.mn", ""}})
	w.provider.say(refused)
	w.signHash(200, "bold", hashOf("a"))
	w.work()
	w.provider.say(approved)
	w.signDocument(map[string]any{"pseudonym": "bold", "title": "Contract", "document": aPDF("x"), "notify": contact{"sms", "+97699000000", "en"}})
	w.work()
	send := func() {
		if err := w.e.sendNotices(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	w.answer = 503
	send()
	if n := w.count(`SELECT count(*) FROM notices`); len(w.messages) != 3 || n != 3 {
		t.Fatalf("while the Messaging block is away, %d were given and %d are kept", len(w.messages), n)
	}
	w.answer, w.messages = 200, nil
	send() // not before their time
	if len(w.messages) != 0 {
		t.Error("they were tried again at once")
	}
	w.exec(`UPDATE notices SET next_at = created_at`)
	send()
	if n := w.count(`SELECT count(*) FROM notices`); len(w.messages) != 3 || n != 0 {
		t.Fatalf("%d were given and %d are kept", len(w.messages), n)
	}
	all, _ := json.Marshal(w.messages)
	for _, want := range []string{"bold@example.mn", "Таны гэрчилгээг гарын үсэг зурахад бүртгэлээ", "татгалзсан", "+97699000000", "Your signature was made"} {
		if !bytes.Contains(all, []byte(want)) {
			t.Errorf("nobody was told %q", want)
		}
	}
}

func TestTheDatabaseDoesNotSayWhoSignedWhat(t *testing.T) {
	w := newWorld(t)
	w.register(bold, "somebody", map[string]any{"notify": contact{"email", "bold@example.mn", ""}})
	w.signDocument(map[string]any{"individualId": bold, "title": "Нууц гэрээ", "document": aPDF("secret text")})
	w.work()
	for _, table := range []string{"people", "certificates", "requests", "log", "notices"} {
		var all string
		if err := w.DB().QueryRow(context.Background(), `SELECT coalesce(string_agg(t::text, ' '), '') FROM `+table+` t`).Scan(&all); err != nil {
			t.Fatal(err)
		}
		if all == "" {
			t.Errorf("%s is empty", table)
		}
		for _, secret := range []string{bold, "Нууц", "secret", "IRGEN", "bold@"} {
			if strings.Contains(all, secret) || strings.Contains(all, hex.EncodeToString([]byte(secret))) {
				t.Errorf("%s says %q", table, secret)
			}
		}
	}
	// The document goes after its days, and the log stays.
	w.exec(`UPDATE requests SET finished_at = now() - interval '31 days'`)
	if err := w.e.clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.count(`SELECT count(*) FROM requests`) != 0 || w.count(`SELECT count(*) FROM log`) != 2 {
		t.Error("the wrong things were kept")
	}
}

func TestATimeStampOfAnotherSignatureIsNotTaken(t *testing.T) {
	p, err := newTestProvider(0)
	if err != nil {
		t.Fatal(err)
	}
	stamp, err := p.trust().stamp(context.Background(), []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stampedAt(stamp, []byte("one"), p.authority); err != nil {
		t.Error(err)
	}
	if _, err := stampedAt(stamp, []byte("two"), p.authority); err == nil {
		t.Error("it stamps another signature")
	}
	stranger, err := newTestProvider(0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stampedAt(stamp, []byte("one"), stranger.authority); err == nil {
		t.Error("anybody's authority will do")
	}
}
