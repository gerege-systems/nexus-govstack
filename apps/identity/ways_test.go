package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
)

// device is a passkey held in memory: what a phone does, done in the test.
type device struct {
	key    *ecdsa.PrivateKey
	id     []byte
	origin string
	flags  byte // user present and verified
	count  uint32
}

func newDevice(t *testing.T) *device {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &device{key: key, id: []byte(secret()), origin: issuer, flags: 0x05}
}

var b64 = base64.RawURLEncoding

func (d *device) data(flags byte, more []byte) []byte {
	host := sha256.Sum256([]byte(strings.TrimPrefix(issuer, "https://")))
	d.count++
	return append(binary.BigEndian.AppendUint32(append(host[:], flags), d.count), more...)
}

func (d *device) credential(kind, challenge string, response map[string]string) fields {
	data, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": d.origin})
	response["clientDataJSON"] = b64.EncodeToString(data)
	return fields{"id": b64.EncodeToString(d.id), "rawId": b64.EncodeToString(d.id), "type": "public-key", "response": response}
}

func (d *device) register(t *testing.T, challenge string) fields {
	t.Helper()
	point, err := d.key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	if err != nil {
		t.Fatal(err)
	}
	attested := append(binary.BigEndian.AppendUint16(make([]byte, 16), uint16(len(d.id))), append(slices.Clone(d.id), cose...)...)
	object, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": d.data(d.flags|0x40, attested)})
	if err != nil {
		t.Fatal(err)
	}
	return d.credential("webauthn.create", challenge, map[string]string{"attestationObject": b64.EncodeToString(object)})
}

func (d *device) sign(t *testing.T, challenge, person string) fields {
	t.Helper()
	data := d.data(d.flags, nil)
	c := d.credential("webauthn.get", challenge, map[string]string{"authenticatorData": b64.EncodeToString(data), "userHandle": b64.EncodeToString([]byte(person))})
	response := c["response"].(map[string]string)
	client, _ := b64.DecodeString(response["clientDataJSON"])
	digest := sha256.Sum256(client)
	signed := sha256.Sum256(append(data, digest[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, d.key, signed[:])
	if err != nil {
		t.Fatal(err)
	}
	response["signature"] = b64.EncodeToString(signature)
	return c
}

func transactionOn(page *httptest.ResponseRecorder) string {
	_, rest, _ := strings.Cut(page.Body.String(), `data-transaction="`)
	id, _, _ := strings.Cut(rest, `"`)
	return id
}

// addPasskey adds one on the person's page.
func (j *jar) addPasskey(d *device) int {
	j.t.Helper()
	asked := j.send("POST", "/me/passkey", nil, fields{})
	if asked.Code != 200 {
		return asked.Code
	}
	return j.send("POST", "/me/passkey", nil, fields{"credential": d.register(j.t, j.parse(asked).text("publicKey", "challenge"))}).Code
}

// withPasskey tries a passkey on a sign-in page.
func (j *jar) withPasskey(page *httptest.ResponseRecorder, d *device) int {
	j.t.Helper()
	asked := j.send("POST", "/authorize/passkey", nil, fields{"transactionId": transactionOn(page)})
	if asked.Code != 200 {
		return asked.Code
	}
	owner := j.one(`SELECT id::text FROM people ORDER BY created_at LIMIT 1`)
	answer := fields{"transactionId": transactionOn(page), "credential": d.sign(j.t, j.parse(asked).text("publicKey", "challenge"), owner)}
	code := j.send("POST", "/authorize/passkey", nil, answer).Code
	if again := j.send("POST", "/authorize/passkey", nil, answer).Code; again == 204 {
		j.t.Error("the same answer was taken twice")
	}
	return code
}

func (j *jar) withCode(page *httptest.ResponseRecorder, who, code string) int {
	j.t.Helper()
	return j.send("POST", "/authorize/code", nil, fields{"transactionId": transactionOn(page), "individualId": who, "code": code}).Code
}

// levelled registers a service that takes these levels.
func (w *world) levelled(id string, acrs ...string) {
	w.software(id, fields{"authContextRefs": acrs})
}

func TestAPasskeySignsInWhereItWillDo(t *testing.T) {
	w := newWorld(t)
	w.levelled("mail", levelSubstantial)
	w.levelled("tax", levelHigh)
	d := newDevice(t)
	j := w.newJar()
	if code := j.addPasskey(d); code != 403 {
		t.Errorf("a stranger adds a passkey: %d", code)
	}
	j.me()
	w.exec(`UPDATE sessions SET authenticated_at = now() - interval '11 minutes'`)
	if code := j.addPasskey(d); code != 403 {
		t.Errorf("a passkey is added long after the e-ID: %d", code)
	}
	w.exec(`UPDATE sessions SET authenticated_at = now(), level = 'substantial'`)
	if code := j.addPasskey(d); code != 403 {
		t.Errorf("a weaker way adds a passkey: %d", code)
	}
	w.exec(`UPDATE sessions SET level = 'high'`)
	elsewhere := newDevice(t)
	elsewhere.origin = "https://evil.example"
	if code := j.addPasskey(elsewhere); code != 403 {
		t.Errorf("a passkey of another site: %d", code)
	}
	if code := j.addPasskey(d); code != 204 {
		t.Fatalf("the passkey was not added: %d", code)
	}
	if w.count(`SELECT count(*) FROM people WHERE kept IS NOT NULL AND position('Сорил'::bytea IN kept) = 0`) != 1 {
		t.Error("what is kept is not kept, or can be read")
	}

	other := w.newJar()
	low := url.Values{"acr_values": {"substantial"}}
	page := other.open("mail", low)
	if !strings.Contains(page.Body.String(), `id="passkey"`) || strings.Contains(page.Body.String(), `id="code"`) {
		t.Error("the page does not offer the passkey alone")
	}
	d.flags = 0x01 // nobody was verified
	if code := other.withPasskey(page, d); code != 403 {
		t.Errorf("a passkey without its owner: %d", code)
	}
	d.flags = 0x05
	if code := other.withPasskey(page, d); code != 204 {
		t.Fatalf("the passkey did not sign in: %d", code)
	}
	if s := other.page(page, "/authorize/status", fields{}).text("status"); s != "consent" {
		t.Fatalf("the page says %s", s)
	}
	to, _ := url.Parse(other.page(page, "/authorize/consent", fields{"accept": true, "claims": []string{"name"}}).text("goto"))
	token := w.redeem(200, "mail", to.Query().Get("code"), nil, clientSecret)
	if c := w.claimsOf(token.text("id_token")); c["acr"] != levelSubstantial || !slices.Contains(c["amr"].([]any), any("mfa")) {
		t.Errorf("the ID token says %v %v", c["acr"], c["amr"])
	}
	w.Do(200, "GET", "/oidc/userinfo", token.text("access_token"), "")

	// A service that takes the e-ID alone does not get it, whatever the address says.
	page = other.open("tax", low)
	if strings.Contains(page.Body.String(), `id="passkey"`) || other.withPasskey(page, d) != 403 {
		t.Error("the passkey was enough for a service that wants the e-ID")
	}
	if rec := other.open("tax", url.Values{"prompt": {"none"}}); answerOf(t, rec).Get("error") != "login_required" {
		t.Error("the session was enough for a service that wants the e-ID")
	}

	// It lasts no longer than the proof behind it.
	for change, back := range map[string]string{
		`UPDATE people SET proved_at = now() - interval '91 days'`: `UPDATE people SET proved_at = now()`,
		`UPDATE people SET disabled_at = now()`:                    `UPDATE people SET disabled_at = NULL`,
	} {
		w.exec(change)
		n := w.newJar()
		if code := n.withPasskey(n.open("mail", low), d); code != 403 {
			t.Errorf("after %s: %d", change, code)
		}
		w.exec(back)
	}
	d.count = 0 // a copy
	n := w.newJar()
	if code := n.withPasskey(n.open("mail", low), d); code != 403 {
		t.Errorf("a copied passkey: %d", code)
	}

	j.press("/me/passkey/remove", url.Values{"passkey": {w.one(`SELECT id::text FROM passkeys`)}})
	d.count = 100
	n = w.newJar()
	if code := n.withPasskey(n.open("mail", low), d); code != 403 {
		t.Errorf("a removed passkey: %d", code)
	}
	if w.count(`SELECT count(*) FROM people WHERE kept IS NOT NULL OR proved_at IS NOT NULL`) != 0 {
		t.Error("the person's data stayed after the last way was removed")
	}
	if page := j.send("GET", "/me", nil, nil).Body.String(); !strings.Contains(page, texts["mn"][didAddWay]) || !strings.Contains(page, texts["mn"][didRemoveWay]) {
		t.Error("the history does not have it")
	}
}

func TestAnAuthenticatorsCodeSignsIn(t *testing.T) {
	w := newWorld(t)
	w.levelled("news", levelLow)
	w.levelled("mail", levelSubstantial)
	w.provider.who = &evidence{id: person, register: "АА00112233", attributes: map[string]string{"name": "Сорил Иргэн"}}
	j := w.newJar()
	j.me()
	j.press("/me/authenticator", nil)
	page := j.send("GET", "/me", nil, nil).Body.String()
	found := regexp.MustCompile(`<code>([A-Z2-7]{32})</code>`).FindStringSubmatch(page)
	if found == nil || !strings.Contains(page, `src="data:image/png;base64,`) {
		t.Fatalf("the page does not show the key: %s", page)
	}
	key, err := secretText.DecodeString(found[1])
	if err != nil {
		t.Fatal(err)
	}
	now := func() int64 { return time.Now().Unix() / codeStep }
	if to := j.send("POST", "/me/authenticator", url.Values{"code": {"abc"}}, nil).Header().Get("Location"); !strings.Contains(to, "wrong=code") {
		t.Errorf("sent to %s", to)
	}
	low := url.Values{"acr_values": {"low"}}
	try := func(client, who, code string) int {
		n := w.newJar()
		return n.withCode(n.open(client, low), who, code)
	}
	if code := try("news", person, codeAt(key, now())); code != 403 {
		t.Errorf("before it was linked: %d", code)
	}
	used := now() - 1
	j.press("/me/authenticator", url.Values{"code": {codeAt(key, used)}})
	if strings.Contains(j.send("GET", "/me", nil, nil).Body.String(), found[1]) {
		t.Error("the key is shown again")
	}
	if code := try("news", person, codeAt(key, used)); code != 403 {
		t.Errorf("a used code: %d", code)
	}
	n := w.newJar()
	at := n.open("news", low)
	spaced := codeAt(key, now())
	if code := n.withCode(at, "АА00112233", spaced[:3]+" "+spaced[3:]); code != 204 {
		t.Fatalf("the code did not sign in: %d", code)
	}
	if s := n.page(at, "/authorize/status", fields{}).text("status"); s != "consent" {
		t.Errorf("the page says %s", s)
	}
	if code := try("mail", person, codeAt(key, now()+1)); code != 403 {
		t.Errorf("a code where a passkey is needed: %d", code)
	}

	// Nobody learns whose number is somebody's, nor guesses for long.
	w.exec(`DELETE FROM attempts`)
	for _, who := range []string{person, "nobody"} {
		var got []int
		for range asksInTenMinutes + 1 {
			got = append(got, try("news", who, "abc"))
		}
		if want := []int{403, 403, 403, 403, 403, 429}; !slices.Equal(got, want) {
			t.Errorf("%s gets %v", who, got)
		}
	}
	w.exec(`DELETE FROM attempts`)
	w.exec(`UPDATE authenticators SET step = 0, failures = 20`)
	if code := try("news", person, codeAt(key, now())); code != 403 {
		t.Errorf("after twenty wrong codes: %d", code)
	}
	if !strings.Contains(j.send("GET", "/me", nil, nil).Body.String(), texts["mn"]["stopped"]) {
		t.Error("the page does not say that it stopped")
	}
	w.newJar().me()
	if code := try("news", person, codeAt(key, now())); code != 204 {
		t.Errorf("after the e-ID: %d", code)
	}
	j.press("/me/authenticator/remove", nil)
	if w.count(`SELECT count(*) FROM people WHERE kept IS NOT NULL`)+w.count(`SELECT count(*) FROM authenticators`) != 0 {
		t.Error("something of it stayed")
	}
}

// The codes are those of RFC 6238, appendix B (its last six digits).
func TestCodesAreTheStandards(t *testing.T) {
	key := []byte("12345678901234567890")
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 20000000000: "353130"} {
		if got := codeAt(key, at/codeStep); got != want {
			t.Errorf("at %d it is %s, want %s", at, got, want)
		}
	}
}
