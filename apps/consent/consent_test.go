package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"math/big"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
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

// world is a block with an active agreement and a person.
type world struct {
	blocktest.Block
	t      *testing.T
	c      *consent
	key    string // may do everything
	person string
}

const agreementJSON = `{"dataAgreement":{"version":"1.0","purpose":"Registration","lawfulBasis":"consent","dpia":"Assessed","active":true,"forgettable":true,
	"controller":{"name":"Ministry","url":"https://example.mn"},"dataAttributes":[{"name":"age","sensitivity":"personal","category":"age"}],
	"policy":{"name":"Privacy","version":"1","url":"https://example.mn/privacy/1"}}}`

func newWorld(t *testing.T, r *roots) *world {
	t.Helper()
	w := &world{t: t}
	w.Block = blocktest.New(t, options(), func(b *blocksdk.Block) { w.c = setup(b, r) })
	_, w.key = w.Key(permConfig, permRecord, permVerify, permAudit, blocksdk.PermWebhooks)
	w.do(200, "POST", "/config/data-agreement/", agreementJSON)
	w.person = w.individual("AA00000000")
	return w
}

func (w *world) individual(external string) string {
	w.t.Helper()
	return w.do(200, "POST", "/service/individual/", `{"individual":{"externalId":"`+external+`","externalIdType":"civil"}}`).get("individual", "id").(string)
}

// object is an answer, read by path.
type object map[string]any

func (o object) get(path ...any) any {
	var at any = map[string]any(o)
	for _, step := range path {
		switch key := step.(type) {
		case string:
			m, _ := at.(map[string]any)
			at = m[key]
		case int:
			l, _ := at.([]any)
			if key >= len(l) {
				return nil
			}
			at = l[key]
		}
	}
	return at
}

func (o object) len(path ...any) int {
	l, _ := o.get(path...).([]any)
	return len(l)
}

// as sends a request about a person, or about nobody.
func (w *world) as(person string, status int, method, path, body string) object {
	w.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+w.key)
	req.Header.Set(headerUser, "Officer One")
	if person != "" {
		req.Header.Set(headerIndividual, person)
	}
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, req)
	if rec.Code != status {
		w.t.Fatalf("%s %s answered %d %s, want %d", method, path, rec.Code, rec.Body, status)
	}
	var o object
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
		w.t.Fatal(err)
	}
	return o
}

func (w *world) do(status int, method, path, body string) object {
	w.t.Helper()
	return w.as("", status, method, path, body)
}

func (w *world) count(sql string, args ...any) (n int) {
	w.t.Helper()
	if err := w.DB().QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) valid(want bool) object {
	w.t.Helper()
	o := w.do(200, "GET", "/audit/verification/", "")
	if o.get("valid") != want {
		w.t.Fatalf("the chain is said to be %v: %v", o.get("valid"), o)
	}
	return o
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestTheDocumentDescribesTheRoutes(t *testing.T) {
	if err := newWorld(t, nil).CheckOpenAPI(); err != nil {
		t.Error(err)
	}
}

func TestAKeyOpensOnlyItsPartOfTheBlock(t *testing.T) {
	w := newWorld(t, nil)
	paths := map[string]string{
		permConfig: "/config/data-agreement/1/", permRecord: "/service/data-agreement/1/",
		permVerify: "/service/verification/consent-records/", permAudit: "/audit/revisions/", blocksdk.PermWebhooks: "/config/webhooks/",
	}
	for permission := range paths {
		_, key := w.Key(permission)
		for needed, path := range paths {
			want := 403
			if needed == permission {
				want = 200
			}
			w.Do(want, "GET", path, key, "")
		}
	}
	w.Do(401, "GET", "/service/policy/1/", "", "")
}

func TestAnAgreementIsUnderVersionControl(t *testing.T) {
	w := newWorld(t, nil)
	first := w.do(200, "GET", "/config/data-agreement/1/", "")
	if first.get("dataAgreement", "id") != "1" || first.get("dataAgreement", "policy", "id") != "1" || first.get("dataAgreement", "lifecycle", "name") != "Complete" {
		t.Fatalf("made %v", first)
	}
	// A policy that changes does not change the agreement that refers to it.
	w.do(200, "PUT", "/config/policy/1/", `{"policy":{"name":"Privacy","version":"2","url":"https://example.mn/privacy/2"}}`)
	if v := w.do(200, "GET", "/config/data-agreement/1/", "").get("dataAgreement", "policy", "version"); v != "1" {
		t.Errorf("the agreement's policy became version %v", v)
	}
	if v := w.do(200, "GET", "/service/policy/1/?revisionId=1", "").get("policy", "version"); v != "1" {
		t.Errorf("revision 1 is version %v", v)
	}
	if n := w.do(200, "GET", "/config/policy/1/revisions/", "").len("revisions"); n != 2 {
		t.Errorf("%d revisions of the policy", n)
	}

	// What was read can be sent back, and is no change.
	same := w.do(200, "PUT", "/config/data-agreement/1/", `{"dataAgreement":`+toJSON(t, first.get("dataAgreement"))+`}`)
	if same.get("revision", "id") != first.get("revision", "id") {
		t.Error("the same agreement again made a revision")
	}
	// Naming the policy without a revision takes its latest.
	changed := w.do(200, "PUT", "/config/data-agreement/1/", `{"dataAgreement":{"version":"1.1","purpose":"Registration and reminders","lawfulBasis":"consent","dpia":"Assessed","active":true,"policy":{"id":"1","name":"","version":"","url":""}}}`)
	if changed.get("dataAgreement", "policy", "version") != "2" || changed.get("revision", "predecessorHash") != first.get("revision", "serializedHash") {
		t.Errorf("changed to %v", changed)
	}

	w.do(409, "DELETE", "/config/policy/1/", "")
	w.do(200, "DELETE", "/config/data-agreement/1/", "")
	w.do(409, "DELETE", "/config/data-agreement/1/", "")
	w.do(409, "PUT", "/config/data-agreement/1/", agreementJSON)
	w.do(200, "DELETE", "/config/policy/1/", "")
	if n := w.do(200, "GET", "/config/data-agreements/", "").len("dataAgreement"); n != 0 {
		t.Errorf("%d agreements after the only one was terminated", n)
	}
	if w.do(200, "GET", "/audit/data-agreements/", "").get("dataAgreements", 0, "active") != false {
		t.Error("an auditor does not see the terminated agreement")
	}
	w.valid(true)

	if n := w.count(`SELECT count(*) FROM block_audit WHERE detail->>'user' = 'Officer One' AND action = ANY ($1)`,
		[]string{"policy.create", "policy.update", "policy.delete", "data-agreement.create", "data-agreement.update", "data-agreement.delete"}); n != 6 {
		t.Errorf("%d of the 6 administrative changes are in the audit log", n)
	}
}

func TestWhatIsWrongIsRefused(t *testing.T) {
	w := newWorld(t, nil)
	for _, path := range []string{"invalid_id", "123!%40%23", "0", "-1", "01"} {
		w.do(400, "GET", "/config/data-agreement/"+path+"/", "")
	}
	w.do(404, "GET", "/config/data-agreement/99/", "")
	w.do(404, "GET", "/config/policy/1/?revisionId=2", "") // the agreement's
	for _, body := range []string{
		`{}`, `{"dataAgreement":{}}`,
		strings.Replace(agreementJSON, `"consent"`, `"because"`, 1),
		strings.Replace(agreementJSON, `"active":true`, `"active":true,"lifecycle":{"name":"Draft"}`, 1),
		strings.Replace(agreementJSON, `"active":true`, `"active":true,"signature":{"id":"1"}`, 1),
		strings.Replace(agreementJSON, `https://example.mn/privacy/1`, `privacy`, 1),
	} {
		w.do(400, "POST", "/config/data-agreement/", body)
	}
	if n := w.count(`SELECT count(*) FROM revisions`); n != 2 {
		t.Errorf("%d revisions, though everything was refused", n)
	}
	w.do(400, "POST", "/service/individual/record/data-agreement/1/", "")
	w.as(w.person, 400, "POST", "/service/individual/record/data-agreement/1/?individualId=00000000-0000-0000-0000-000000000009", "")
	w.as("00000000-0000-0000-0000-000000000009", 404, "POST", "/service/individual/record/data-agreement/1/", "")
}

func TestAPersonAgreesAndTakesItBack(t *testing.T) {
	w := newWorld(t, nil)
	shown := w.do(200, "GET", "/service/data-agreement/1/", "").get("revision", "id").(string)
	given := w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/?revisionId="+shown, "")
	id := given.get("consentRecord", "id").(string)
	if given.get("consentRecord", "optIn") != true || given.get("revision", "authorizedByIndividual", "id") != w.person {
		t.Fatalf("given %v", given)
	}
	if again := w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", ""); again.get("revision", "id") != given.get("revision", "id") {
		t.Error("the same answer again made a revision")
	}
	inForce := func() int {
		return w.do(200, "GET", "/service/verification/consent-records/?dataAgreementId=1&individualId="+w.person, "").len("consentRecords")
	}
	if inForce() != 1 {
		t.Error("the consent is not in force")
	}

	// Somebody else cannot touch it.
	other := w.individual("BB00000000")
	w.as(other, 404, "PUT", "/service/individual/record/consent-record/"+id+"/", `{"consentRecord":{"optIn":false}}`)

	taken := w.as(w.person, 200, "PUT", "/service/individual/record/consent-record/"+id+"/", `{"consentRecord":{"optIn":false}}`)
	if taken.get("consentRecord", "optIn") != false || taken.get("revision", "predecessorHash") != given.get("revision", "serializedHash") {
		t.Errorf("taken back %v", taken)
	}
	if inForce() != 0 {
		t.Error("a consent that was taken back is in force")
	}
	if w.do(200, "GET", "/service/verification/consent-record/"+id+"/", "").get("consentRecord", "optIn") != false {
		t.Error("the record does not say no")
	}
	if n := w.count(`SELECT count(*) FROM block_audit WHERE target = 'consent-record:' || $1`, id); n != 2 {
		t.Errorf("%d audit entries of the person's 2 acts", n)
	}

	// The agreement changes: what the person had seen cannot be agreed to.
	w.do(200, "PUT", "/config/data-agreement/1/", strings.Replace(agreementJSON, "Registration", "Research", 1))
	w.as(w.person, 409, "PUT", "/service/individual/record/consent-record/"+id+"/", `{"consentRecord":{"optIn":true}}`)
	w.as(w.person, 409, "POST", "/service/individual/record/data-agreement/1/?revisionId="+shown, "")
	newer := w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	if newer.get("consentRecord", "id") == id || inForce() != 1 {
		t.Error("a new revision was not agreed to by a record of its own")
	}
	w.as(w.person, 409, "PUT", "/service/individual/record/consent-record/"+id+"/", `{"consentRecord":{"optIn":false}}`)
	if n := w.as(w.person, 200, "GET", "/service/individual/record/data-agreement/1/all/", "").len("consentRecords"); n != 2 {
		t.Errorf("%d records for the agreement", n)
	}
	if o := w.as(w.person, 200, "GET", "/service/individual/record/consent-record/", ""); o.len("consentRecords") != 1 || o.get("consentRecords", 0, "id") != newer.get("consentRecord", "id") {
		t.Errorf("the record that counts is %v", o)
	}

	w.do(200, "DELETE", "/config/data-agreement/1/", "")
	if inForce() != 0 {
		t.Error("a consent to a terminated agreement is in force")
	}
	w.as(other, 409, "POST", "/service/individual/record/data-agreement/1/", "")
	// Taking back is possible even now.
	w.as(w.person, 200, "PUT", "/service/individual/record/consent-record/"+newer.get("consentRecord", "id").(string)+"/", `{"consentRecord":{"optIn":false}}`)
	w.valid(true)
}

func TestAConsentByItsIDSaysWhetherItIsInForce(t *testing.T) {
	w := newWorld(t, nil)
	agree := func(optIn string) string {
		t.Helper()
		return w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/?optIn="+optIn, "").get("consentRecord", "id").(string)
	}
	inForce := func(what, id string, want bool) {
		t.Helper()
		o := w.do(200, "GET", "/service/verification/consent-record/"+id+"/", "")
		if o.get("inForce") != want {
			t.Errorf("%s: optIn %v, inForce %v", what, o.get("consentRecord", "optIn"), o.get("inForce"))
		}
	}
	first := agree("true")
	inForce("a yes", first, true)
	agree("false")
	inForce("a no", first, false)
	agree("true")
	w.do(200, "PUT", "/config/data-agreement/1/", strings.Replace(agreementJSON, "Registration", "Research", 1))
	inForce("a yes to the revision before", first, true) // as the list has it
	second := agree("false")
	inForce("a yes before a newer no", first, false)
	inForce("the newer no", second, false)
	agree("true")
	inForce("the newer yes", second, true)
	w.do(200, "DELETE", "/config/data-agreement/1/", "")
	inForce("a yes to an agreement that was terminated", second, false)
}

func TestADraftIsNotShownToPeople(t *testing.T) {
	w := newWorld(t, nil)
	w.do(200, "POST", "/config/data-agreement/", strings.Replace(agreementJSON, `"active":true`, `"active":false`, 1))
	w.do(404, "GET", "/service/data-agreement/2/", "")
	w.as(w.person, 404, "POST", "/service/individual/record/data-agreement/2/", "")
}

// authority issues the certificates of the tests.
type authority struct {
	t    *testing.T
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(raw)
	if err != nil {
		t.Fatal(err)
	}
	return authority{t, cert, key}
}

func (a authority) roots() *roots {
	pool := x509.NewCertPool()
	pool.AddCert(a.cert)
	return &roots{pool}
}

// sign is the protected header and the signature of a person's JWS.
func (a authority) sign(number, payload string) (header, signature string) {
	a.t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		a.t.Fatal(err)
	}
	raw, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "Person", SerialNumber: "PNOMN-" + number},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageContentCommitment}, a.cert, key.Public(), a.key)
	if err != nil {
		a.t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithHeader("x5c", [][]byte{raw}))
	if err != nil {
		a.t.Fatal(err)
	}
	jws, err := signer.Sign([]byte(payload))
	if err != nil {
		a.t.Fatal(err)
	}
	compact, err := jws.DetachedCompactSerialize()
	if err != nil {
		a.t.Fatal(err)
	}
	parts := strings.Split(compact, ".")
	return parts[0], parts[2]
}

func TestAPersonSignsWithTheirCertificate(t *testing.T) {
	ca := newAuthority(t)
	w := newWorld(t, ca.roots())
	draft := w.as(w.person, 200, "POST", "/service/individual/record/consent-record/draft/?dataAgreementId=1", "")
	if w.count(`SELECT count(*) FROM records`) != 0 || draft.get("consentRecord", "id") != nil {
		t.Fatal("a draft was kept")
	}
	payload := draft.get("signature", "payload").(string)
	send := func(status int, edit func(record, signature map[string]any)) object {
		t.Helper()
		var body map[string]map[string]any
		if err := json.Unmarshal([]byte(toJSON(t, draft)), &body); err != nil {
			t.Fatal(err)
		}
		edit(body["consentRecord"], body["signature"])
		return w.do(status, "POST", "/service/individual/record/consent-record/", toJSON(t, body))
	}
	signedBy := func(a authority, number string) func(_, s map[string]any) {
		return func(_, s map[string]any) { s["verificationJwsHeader"], s["signature"] = a.sign(number, payload) }
	}

	send(400, func(_, _ map[string]any) {}) // not signed
	send(400, signedBy(newAuthority(t), "AA00000000"))
	send(400, signedBy(ca, "BB00000000"))
	send(400, func(record, s map[string]any) { // signed yes, sent no
		signedBy(ca, "AA00000000")(record, s)
		record["optIn"] = false
	})
	send(400, func(_, s map[string]any) { // one payload signed, another sent
		s["verificationJwsHeader"], s["signature"] = ca.sign("AA00000000", payload+" ")
	})
	send(400, func(_, s map[string]any) { // the field and the payload differ
		signedBy(ca, "AA00000000")(nil, s)
		s["verificationSignedAs"] = "delegate"
	})
	var used string
	made := send(200, func(record, s map[string]any) {
		signedBy(ca, "AA00000000")(record, s)
		used = toJSON(t, map[string]any{"consentRecord": record, "signature": s})
	})
	if made.get("consentRecord", "state") != "signed" || made.get("consentRecord", "signature", "id") != made.get("signature", "id") || made.get("signature", "id") == nil {
		t.Fatalf("kept %v", made)
	}

	// Taken back, the consent is not signed any more, and the old signature
	// does not bring it back.
	record := "/service/individual/record/consent-record/" + made.get("consentRecord", "id").(string) + "/"
	if o := w.as(w.person, 200, "PUT", record, `{"consentRecord":{"optIn":false}}`); o.get("consentRecord", "state") != "unsigned" || o.get("consentRecord", "signature") != nil {
		t.Errorf("taken back %v", o)
	}
	w.do(409, "POST", "/service/individual/record/consent-record/", used)

	// A record that is there can be signed too: here, the no.
	w.as(w.person, 409, "PUT", record+"signature/", `{"signature":{"signature":"x"}}`)
	prepared := w.as(w.person, 200, "POST", record+"signature/", `{"signature":{}}`)
	header, signature := ca.sign("AA00000000", prepared.get("signature", "payload").(string))
	signed := w.as(w.person, 200, "PUT", record+"signature/", toJSON(t, map[string]any{"signature": map[string]any{"signature": signature, "verificationJwsHeader": header}}))
	if signed.get("signature", "id") != prepared.get("signature", "id") {
		t.Error("the signature changed its id")
	}
	if o := w.do(200, "GET", "/audit/consent-record/"+made.get("consentRecord", "id").(string)+"/", ""); o.get("consentRecord", "state") != "signed" || o.get("consentRecord", "optIn") != false {
		t.Errorf("the auditor sees %v", o)
	}
	// Who may only ask whether there is consent does not see who signed.
	if o := w.do(200, "GET", "/service/verification/consent-record/"+made.get("consentRecord", "id").(string)+"/", ""); o.get("consentRecord", "signature") != nil {
		t.Error("the signature is shown to a system that verifies")
	}
	w.valid(true)
}

func TestAConsentSignedBeforeANoDoesNotComeAfterIt(t *testing.T) {
	ca := newAuthority(t)
	w := newWorld(t, ca.roots())
	signed := func() string {
		t.Helper()
		draft := w.as(w.person, 200, "POST", "/service/individual/record/consent-record/draft/?dataAgreementId=1", "")
		s := draft["signature"].(map[string]any)
		s["verificationJwsHeader"], s["signature"] = ca.sign("AA00000000", s["payload"].(string))
		return toJSON(t, draft)
	}
	send := func(status int, body string) object {
		t.Helper()
		return w.do(status, "POST", "/service/individual/record/consent-record/", body)
	}
	sent, unsent := signed(), signed()
	id := send(200, sent).get("consentRecord", "id").(string)
	w.as(w.person, 200, "PUT", "/service/individual/record/consent-record/"+id+"/", `{"consentRecord":{"optIn":false}}`)
	if o := send(409, sent); o.get("code") != "SIGNATURE_USED" {
		t.Errorf("the one that was used: %v", o)
	}
	if o := send(409, unsent); o.get("code") != "RECORD_CHANGED" {
		t.Errorf("the one from before the no: %v", o)
	}
	// Being forgotten makes neither of them new.
	w.as(w.person, 200, "DELETE", "/service/individual/record/", "")
	if o := send(409, sent); o.get("code") != "SIGNATURE_USED" {
		t.Errorf("the one that was used, after forgetting: %v", o)
	}
	if o := send(409, unsent); o.get("code") != "RECORD_CHANGED" {
		t.Errorf("the one from before the no, after forgetting: %v", o)
	}
	if o := send(200, signed()); o.get("consentRecord", "state") != "signed" {
		t.Errorf("a new one: %v", o)
	}
}

func TestASignatureOnPaperIsAttested(t *testing.T) {
	w := newWorld(t, nil)
	id := w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "").get("consentRecord", "id").(string)
	path := "/service/individual/record/consent-record/" + id + "/signature/"
	w.as(w.person, 200, "POST", path, `{"signature":{"verificationMethod":"attested"}}`)
	w.as(w.person, 400, "PUT", path, `{"signature":{"signature":"paper"}}`) // no artifact
	prepared := w.as(w.person, 200, "POST", path, `{"signature":{"verificationMethod":"attested","verificationArtifact":"scan 17","verificationSignedAs":"delegate","verificationSignedBy":"A parent"}}`)
	w.as(w.person, 200, "PUT", path, toJSON(t, map[string]any{"signature": map[string]any{"signature": "paper", "payload": prepared.get("signature", "payload")}}))
	// Without a trusted issuer a certificate's signature is not taken on trust.
	w.as(w.person, 200, "POST", path, `{"signature":{"verificationMethod":"jws-x5c"}}`)
	w.as(w.person, 409, "PUT", path, `{"signature":{"signature":"x","verificationJwsHeader":"x"}}`)
	if o := w.as(w.person, 200, "GET", "/service/individual/record/data-agreement/1/", ""); o.get("consentRecord", "signature", "verificationArtifact") != "scan 17" {
		t.Errorf("the record is %v", o)
	}
}

func TestRevisionsCannotBeTamperedWith(t *testing.T) {
	w := newWorld(t, nil)
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	head := w.valid(true)
	shared := w.do(200, "GET", "/audit/data-agreement/1/", "").get("revision").(map[string]any)
	verify := func(want bool) {
		t.Helper()
		if o := w.do(200, "POST", "/audit/verification/", toJSON(t, map[string]any{"revision": shared})); o.get("valid") != want {
			t.Errorf("a shared revision is said to be %v", o)
		}
	}
	verify(true)
	shared["serializedSnapshot"] = strings.Replace(shared["serializedSnapshot"].(string), "Registration", "Marketing", 1)
	verify(false)
	shared["serializedHash"] = digest(shared["serializedSnapshot"].(string))
	shared["chainHash"] = chain(shared["previousChainHash"].(string), shared["serializedHash"].(string))
	verify(false)

	ctx := context.Background()
	for _, sql := range []string{`UPDATE revisions SET snapshot = 'x' WHERE id = 1`, `UPDATE revisions SET snapshot = NULL WHERE id = 1`,
		`DELETE FROM revisions WHERE id = 1`, `TRUNCATE revisions CASCADE`} {
		if _, err := w.DB().Exec(ctx, sql); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: %v", sql, err)
		}
	}
	// Somebody who can turn the database's own guard off is still seen.
	tamper := func(sql string) {
		t.Helper()
		if _, err := w.DB().Exec(ctx, `ALTER TABLE revisions DISABLE TRIGGER USER; `+sql+`; ALTER TABLE revisions ENABLE TRIGGER USER`); err != nil {
			t.Fatal(err)
		}
	}
	tamper(`UPDATE revisions SET snapshot = replace(snapshot, 'Registration', 'Marketing') WHERE id = 2`)
	if o := w.valid(false); o.len("wrong") != 1 || o.get("wrong", 0, "revisionId") != "2" {
		t.Errorf("found %v", o)
	}
	tamper(`UPDATE revisions SET snapshot = replace(snapshot, 'Marketing', 'Registration') WHERE id = 2`)
	w.valid(true)
	tamper(`UPDATE revisions SET by_other = 'Nobody' WHERE id = 2`)
	w.valid(false)
	tamper(`UPDATE revisions SET by_other = snapshot::jsonb->>'authorizedByOther' WHERE id = 2`)
	w.valid(true)

	// The newest cut off shows to an auditor who kept the head.
	tamper(`UPDATE records SET revision_id = NULL; DELETE FROM revisions WHERE id = 3`)
	w.valid(true)
	w.do(404, "GET", "/audit/verification/?after="+head.get("head", "revisionId").(string), "")
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/?optIn=false", "")
	if o := w.do(200, "GET", "/audit/verification/?after=3&chainHash="+head.get("head", "chainHash").(string), ""); o.get("valid") != false {
		t.Error("another chain passes for the one that was kept")
	}
}

func TestASharedRevisionIsComparedWithTheKeptOne(t *testing.T) {
	w := newWorld(t, nil)
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	shared := func(schema string) map[string]any {
		t.Helper()
		return w.do(200, "GET", "/audit/revisions/?schemaName="+schema, "").get("revisions", 0).(map[string]any)
	}
	verify := func(what string, want bool, revision map[string]any) {
		t.Helper()
		if o := w.do(200, "POST", "/audit/verification/", toJSON(t, map[string]any{"revision": revision})); o.get("valid") != want {
			t.Errorf("%s: %v", what, o)
		}
	}
	verify("as it was given", true, shared("ConsentRecord"))
	bare := shared("ConsentRecord")
	delete(bare, "serializedSnapshot")
	verify("without what was hashed", false, bare)
	agreement := shared("DataAgreement")
	delete(agreement, "serializedSnapshot")
	agreement["schemaName"] = "ConsentRecord"
	verify("an agreement that is called a record", false, agreement)

	// Once the person is forgotten, there is less to compare with.
	before := shared("ConsentRecord")
	w.as(w.person, 200, "DELETE", "/service/individual/record/", "")
	verify("from before the person was forgotten", true, before)
	verify("from after", true, shared("ConsentRecord"))
	for field, value := range map[string]any{"objectId": "22222222-2222-2222-2222-222222222222", "timestamp": "2001-01-01T00:00:00Z",
		"authorizedByOther": "Somebody else", "authorizedByIndividual": map[string]any{"id": w.person}, "predecessorHash": "x"} {
		changed := shared("ConsentRecord")
		changed[field] = value
		verify("another "+field, false, changed)
	}
	// It may have been shared before the object changed.
	w.do(200, "PUT", "/config/policy/1/", `{"policy":{"name":"Privacy","version":"2","url":"https://example.mn/privacy/2"}}`)
	old := w.do(200, "GET", "/audit/revisions/?schemaName=Policy&sort=timestamp", "").get("revisions", 0).(map[string]any)
	delete(old, "successor")
	verify("from before a change", true, old)
}

func TestAnAuditorFiltersAndSorts(t *testing.T) {
	w := newWorld(t, nil)
	w.do(200, "PUT", "/config/policy/1/", `{"policy":{"name":"Privacy","version":"2","url":"https://example.mn/privacy/2"}}`)
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	ids := func(query string) string {
		t.Helper()
		o := w.do(200, "GET", "/audit/revisions/?"+query, "")
		var all []string
		for i := range o.len("revisions") {
			all = append(all, o.get("revisions", i, "id").(string))
		}
		return strings.Join(all, " ")
	}
	for query, want := range map[string]string{
		"":                                      "4 3 2 1",
		"sort=timestamp":                        "1 2 3 4",
		"sort=schemaName":                       "4 2 3 1",
		"sort=-schemaName&limit=1":              "3",
		"schemaName=Policy":                     "3 1",
		"schemaName=Policy&objectId=1&offset=1": "1",
		"individualId=" + w.person:              "4",
		"authorizedByOther=Officer":             "4 3 2 1",
		"authorizedByOther=Nobody":              "",
		"from=2999-01-01T00:00:00Z":             "",
		"to=2999-01-01T00:00:00Z":               "4 3 2 1",
	} {
		if got := ids(query); got != want {
			t.Errorf("%s gives %q, want %q", query, got, want)
		}
	}
	w.do(400, "GET", "/audit/revisions/?sort=snapshot", "")
	w.do(400, "GET", "/audit/revisions/?limit=0", "")
}

func TestAPersonIsForgottenAndTheChainHolds(t *testing.T) {
	w := newWorld(t, nil)
	kept := strings.Replace(agreementJSON, `"forgettable":true`, `"forgettable":false`, 1)
	w.do(200, "POST", "/config/data-agreement/", kept)
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/2/", "")
	w.as(w.person, 200, "DELETE", "/service/individual/record/", "")
	if o := w.as(w.person, 200, "GET", "/service/individual/record/consent-record/", ""); o.len("consentRecords") != 1 || o.get("consentRecords", 0, "dataAgreement", "id") != "2" {
		t.Errorf("left are %v", o)
	}
	if n := w.count(`SELECT count(*) FROM revisions WHERE snapshot LIKE '%' || $1 || '%'`, w.person); n != 1 {
		t.Errorf("%d revisions name the person", n)
	}
	w.valid(true)
}

// The older answers cannot be forgotten here, and the newest can.
func TestForgettingBringsNoOlderConsentIntoForce(t *testing.T) {
	for _, newest := range []string{"false", "true"} {
		t.Run("newest="+newest, func(t *testing.T) {
			w := newWorld(t, nil)
			w.do(200, "POST", "/config/webhook/", `{"webhook":{"payloadUrl":"https://example.mn/hook","contentType":"application/json","disabled":false,"secretKey":""}}`)
			w.do(200, "POST", "/config/data-agreement/", strings.Replace(agreementJSON, `"forgettable":true`, `"forgettable":false`, 1))
			old := w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/2/", "").get("consentRecord", "id").(string)
			w.do(200, "PUT", "/config/data-agreement/2/", strings.Replace(agreementJSON, `"version":"1.0"`, `"version":"2.0"`, 1))
			w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/2/?optIn="+newest, "")
			before := w.events()[eventRecord]
			w.as(w.person, 200, "DELETE", "/service/individual/record/", "")
			if o := w.do(200, "GET", "/service/verification/consent-records/?individualId="+w.person, ""); o.len("consentRecords") != 0 {
				t.Errorf("in force are %v", o)
			}
			if o := w.do(200, "GET", "/audit/consent-record/"+old+"/", ""); o.get("consentRecord", "optIn") != false || o.get("revision", "authorizedByIndividual", "id") != w.person {
				t.Errorf("the older record is %v", o)
			}
			want := map[string]int{"false": 1, "true": 2}[newest] // one for each yes
			if n := w.events()[eventRecord] - before; n != want {
				t.Errorf("%d events, want %d", n, want)
			}
			w.valid(true)
		})
	}
}

func TestWhoAPersonIsElsewhereIsNotReadable(t *testing.T) {
	w := newWorld(t, nil)
	if again := w.individual("AA00000000"); again != w.person {
		t.Error("the same person got another id")
	}
	if w.do(200, "GET", "/service/individual/"+w.person+"/", "").get("individual", "externalId") != "AA00000000" {
		t.Error("the external id was not kept")
	}
	var sealed []byte
	if err := w.DB().QueryRow(context.Background(), `SELECT sealed || fingerprint FROM individuals`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("AA00000000")) {
		t.Error("the external id is readable in the database")
	}
	other := w.individual("BB00000000")
	w.do(409, "PUT", "/service/individual/"+other+"/", `{"individual":{"externalId":"AA00000000","externalIdType":"civil"}}`)
	w.do(200, "PUT", "/service/individual/"+other+"/", `{"individual":{"externalId":"CC00000000","externalIdType":"civil"}}`)
	w.as(other, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	w.do(409, "PUT", "/service/individual/"+other+"/", `{"individual":{"externalId":"DD00000000","externalIdType":"civil"}}`)
}

// events are those that were announced, by type.
func (w *world) events() map[string]int {
	w.t.Helper()
	rows, err := w.DB().Query(context.Background(), `SELECT type FROM block_events e JOIN block_deliveries d ON d.event_id = e.id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	all := map[string]int{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			w.t.Fatal(err)
		}
		all[name]++
	}
	return all
}

func TestPeopleAreToldOfAChangeUnlessItIsTurnedOff(t *testing.T) {
	w := newWorld(t, nil)
	hook := w.do(200, "POST", "/config/webhook/", `{"webhook":{"payloadUrl":"https://example.mn/hook","contentType":"application/json","disabled":false,"secretKey":""}}`)
	if !strings.HasPrefix(hook.get("webhook", "secretKey").(string), "whsec_") {
		t.Errorf("the webhook is %v", hook)
	}
	other := w.individual("BB00000000")
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	w.as(other, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	if n := w.events()[eventRecord]; n != 2 {
		t.Errorf("%d events of 2 consents", n)
	}
	change := func(purpose, extra string) {
		t.Helper()
		w.do(200, "PUT", "/config/data-agreement/1/", strings.Replace(agreementJSON, `"Registration"`, `"`+purpose+`"`+extra, 1))
		if err := w.c.notifyDue(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	told := func(want int) {
		t.Helper()
		if n := w.events()[eventNotify]; n != want {
			t.Errorf("people were told %d times, want %d", n, want)
		}
	}
	change("Second", "")
	told(1) // both, in one event
	change("Third", `,"notifyIndividuals":false`)
	told(1)
	if o := w.as(w.person, 200, "GET", "/service/individual/notification/", ""); o.get("notification", "enabled") != true {
		t.Errorf("at first %v", o)
	}
	for _, person := range []string{w.person, other} {
		w.as(person, 200, "PUT", "/service/individual/notification/", `{"notification":{"enabled":false}}`)
	}
	change("Fourth", "")
	told(1)

	// A key that may not see records is not told of them.
	_, config := w.Key(permConfig, blocksdk.PermWebhooks)
	w.Do(200, "POST", "/config/webhook/", config, `{"webhook":{"payloadUrl":"https://example.mn/other","contentType":"","disabled":false,"secretKey":""}}`)
	before := w.events()
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/", "")
	if n := w.events()[eventRecord] - before[eventRecord]; n != 1 {
		t.Errorf("%d subscribers were told of a record", n)
	}

	id := hook.get("webhook", "id").(string)
	w.do(200, "PUT", "/config/webhook/"+id+"/", `{"webhook":{"payloadUrl":"https://example.mn/hook","contentType":"application/json","disabled":true,"secretKey":""}}`)
	before = w.events()
	w.as(w.person, 200, "POST", "/service/individual/record/data-agreement/1/?optIn=false", "")
	if n := w.events()[eventRecord] - before[eventRecord]; n != 0 {
		t.Error("a disabled webhook was sent to")
	}
	w.Do(404, "GET", "/config/webhook/"+id+"/", config, "")
	w.do(200, "DELETE", "/config/webhook/"+id+"/", "")
	w.do(404, "GET", "/config/webhook/"+id+"/", "")
}

func TestManyAtOnceMakeOneChain(t *testing.T) {
	w := newWorld(t, nil)
	people := []string{w.person, w.individual("BB00000000"), w.individual("CC00000000")}
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Go(func() {
			path, body, method := "/service/individual/record/data-agreement/1/?optIn="+map[bool]string{true: "true", false: "false"}[i%2 == 0], "", "POST"
			if i%10 == 9 {
				path, body, method = "/config/data-agreement/1/", strings.Replace(agreementJSON, "Registration", "Purpose "+string(rune('A'+i/10)), 1), "PUT"
			}
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+w.key)
			req.Header.Set(headerIndividual, people[i%3])
			rec := httptest.NewRecorder()
			w.Router.ServeHTTP(rec, req)
			if rec.Code != 200 {
				t.Errorf("%s %s answered %d %s", method, path, rec.Code, rec.Body)
			}
		})
	}
	wg.Wait()
	w.valid(true)
}
