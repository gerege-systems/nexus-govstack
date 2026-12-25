package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blocktest"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
	"github.com/jackc/pgx/v5"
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

const (
	issuer   = "https://identity.example.mn"
	person   = "05a5eecd-8b70-480d-9662-b2e63e4bafdb"
	child    = "100000000001"
	callback = "https://service.example.mn/callback"
)

// scripted is the provider with an answer that the test sets.
type scripted struct {
	testProvider
	says outcome
	who  *evidence // in place of the person who was asked
	asks int
	text string

	callback string
}

func (p *scripted) show(ctx context.Context, text, callback string) (begun, error) {
	p.callback = callback
	return p.testProvider.show(ctx, text, callback)
}

// claims leaves out email, as a provider that has not got it.
func (*scripted) claims() []string {
	return []string{"name", "given_name", "birthdate", "gender", "phone_number"}
}

func (p *scripted) ask(ctx context.Context, id, text string) (begun, error) {
	b, err := p.testProvider.ask(ctx, id, text)
	if err == nil {
		p.asks, p.text = p.asks+1, text
	}
	return b, err
}

func (p *scripted) result(_ context.Context, state []byte) (outcome, *evidence, error) {
	if p.says != approved {
		return p.says, nil, nil
	}
	if p.who != nil {
		return approved, p.who, nil
	}
	_, id, _ := strings.Cut(string(state), " ")
	return approved, &evidence{id: id, attributes: testPeople[id].attributes}, nil
}

type world struct {
	blocktest.Block
	t        *testing.T
	i        *identity
	provider *scripted
	key      string // may do everything
	private  *rsa.PrivateKey
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, provider: &scripted{says: approved}}
	w.Block = blocktest.New(t, options(), func(b *blocksdk.Block) {
		w.i = setup(b, settings{provider: w.provider, issuer: issuer, walletLink: "wallet://link?code="})
	})
	_, w.key = w.Key(permClients, permVerify, permLink, permManage, permAudit, permIntrospect, blocksdk.PermWebhooks)
	var err error
	if w.private, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	return w
}

// tree is a JSON answer, to be looked into.
type tree struct {
	t *testing.T
	v any
}

func (a tree) get(path ...string) any {
	v := a.v
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			a.t.Helper()
			a.t.Fatalf("no %v in %v", path, a.v)
		}
		v = m[p]
	}
	return v
}

func (a tree) text(path ...string) string {
	a.t.Helper()
	s, ok := a.get(path...).(string)
	if !ok {
		a.t.Fatalf("%v is not a text in %v", path, a.v)
	}
	return s
}

func (w *world) parse(rec *httptest.ResponseRecorder) tree {
	w.t.Helper()
	var v any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			w.t.Fatalf("%s: %v", rec.Body, err)
		}
	}
	return tree{w.t, v}
}

func (w *world) do(status int, method, path string, body any) tree {
	w.t.Helper()
	return w.as(w.key, status, method, path, body)
}

func (w *world) as(key string, status int, method, path string, body any) tree {
	w.t.Helper()
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			w.t.Fatal(err)
		}
		raw = string(b)
	}
	return w.parse(w.Do(status, method, path, key, raw))
}

type fields = map[string]any

// govstack sends {requestTime, request}, and wants this error, or none.
func (w *world) govstack(want, method, path string, request fields) tree {
	w.t.Helper()
	a := w.do(200, method, path, fields{"requestTime": time.Now().UTC().Format(time.RFC3339), "request": request})
	got := ""
	if list := a.get("errors").([]any); len(list) > 0 {
		got = list[0].(map[string]any)["errorCode"].(string)
	}
	if got != want {
		w.t.Fatalf("%s %s answered %q, want %q", method, path, got, want)
	}
	return a
}

func (w *world) profile(change fields) fields {
	f := fields{"clientId": "service", "clientName": "Үйлчилгээ", "relyingPartyId": "ministry", "logoUri": "https://service.example.mn/logo.png",
		"redirectUris": []string{callback}, "publicKey": jose.JSONWebKey{Key: w.private.Public()}, "userClaims": []string{"name", "birthdate", "email"},
		"authContextRefs": []string{"idbb:acr:static-code"}, "grantTypes": []string{"authorization_code"}, "clientAuthMethods": []string{"private_key_jwt"}}
	for k, v := range change {
		f[k] = v
	}
	return f
}

func TestTheDocumentDescribesTheRoutes(t *testing.T) {
	if err := newWorld(t).CheckOpenAPI(); err != nil {
		t.Error(err)
	}
}

func TestAClientIsRegisteredByItsOwner(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil)) // the answer was lost, and it is asked again
	w.govstack("duplicate_client_id", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientName": "Another"}))
	for want, change := range map[string]fields{
		"invalid_client_id":    {"clientId": ""},
		"invalid_client_name":  {"clientId": "a", "clientName": " "},
		"invalid_rp_id":        {"clientId": "a", "relyingPartyId": ""},
		"invalid_uri":          {"clientId": "a", "logoUri": "http://service.example.mn/logo.png"},
		"invalid_redirect_uri": {"clientId": "a", "redirectUris": []string{"http://service.example.mn/"}},
		"invalid_acr":          {"clientId": "a", "authContextRefs": []string{"idbb:acr:other"}},
		"invalid_claim":        {"clientId": "a", "userClaims": []string{}},
		"invalid_grant_type":   {"clientId": "a", "grantTypes": []string{"implicit"}},
		"invalid_client_auth":  {"clientId": "a", "clientAuthMethods": []string{"none"}},
		"invalid_public_key":   {"clientId": "a", "publicKey": jose.JSONWebKey{Key: []byte("a shared secret is not a public key")}},
	} {
		w.govstack(want, "POST", "/client-mgmt/oidc-client", w.profile(change))
	}
	// A private key sent by mistake is not taken either.
	w.govstack("invalid_public_key", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientId": "a", "publicKey": jose.JSONWebKey{Key: w.private}}))

	change := w.profile(fields{"status": "inactive", "clientName": "New"})
	w.govstack("", "PUT", "/client-mgmt/oidc-client/service", change)
	w.govstack("invalid_client_id", "PUT", "/client-mgmt/oidc-client/another", change)
	if c, err := w.i.clientByID(context.Background(), "service"); err != nil || c != nil {
		t.Errorf("an inactive client is still there: %v %v", c, err)
	}
	mine := w.key
	_, w.key = w.Key(permClients)
	w.govstack("duplicate_client_id", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	w.govstack("invalid_client_id", "PUT", "/client-mgmt/oidc-client/service", change)
	_, w.key = w.Key(permVerify)
	w.Do(403, "POST", "/client-mgmt/oidc-client", w.key, `{}`)
	w.Do(401, "POST", "/client-mgmt/oidc-client", "", `{}`)
	w.key = mine
}

// browser is a person's, on the sign-in page.
type browser struct {
	*world
	id      string
	cookies []*http.Cookie
}

func (w *world) visit(status int, change url.Values) (*httptest.ResponseRecorder, *browser) {
	w.t.Helper()
	q := url.Values{"client_id": {"service"}, "redirect_uri": {callback}, "response_type": {"code"}, "scope": {"openid"}, "state": {"their-state"}, "nonce": {"their-nonce"}, "prompt": {"consent"},
		"claims": {`{"userinfo":{"name":{"essential":true},"birthdate":null,"email":null}}`}}
	for k, v := range change {
		q[k] = v
	}
	rec := w.Do(status, "GET", "/authorize?"+q.Encode(), "", "")
	_, rest, _ := strings.Cut(rec.Body.String(), `data-transaction="`)
	id, _, _ := strings.Cut(rest, `"`)
	return rec, &browser{w, id, rec.Result().Cookies()}
}

func (b *browser) post(status int, path string, body fields) tree {
	b.t.Helper()
	body["transactionId"] = b.id
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest("POST", path, strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range b.cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	b.Router.ServeHTTP(rec, req)
	if rec.Code != status {
		b.t.Fatalf("%s answered %d %s, want %d", path, rec.Code, rec.Body, status)
	}
	if status == http.StatusNoContent {
		return tree{}
	}
	return b.parse(rec)
}

// signIn goes through the page and gives what the client gets.
func (w *world) signIn(who string, claims []string, change url.Values) url.Values {
	w.t.Helper()
	_, b := w.visit(200, change)
	b.post(200, "/authorize/start", fields{"individualId": who})
	if s := b.post(200, "/authorize/status", fields{}).text("status"); s != "consent" {
		w.t.Fatalf("the page says %s", s)
	}
	to, err := url.Parse(b.post(200, "/authorize/consent", fields{"accept": true, "claims": claims}).text("goto"))
	if err != nil || !strings.HasPrefix(to.String(), callback+"?") {
		w.t.Fatalf("sent to %s %v", to, err)
	}
	return to.Query()
}

func (w *world) assertion(key any, change fields) string {
	w.t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	c := fields{"iss": "service", "sub": "service", "aud": issuer + "/oauth/token", "iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix()}
	for k, v := range change {
		c[k] = v
	}
	raw, err := jwt.Signed(signer).Claims(c).Serialize()
	if err != nil {
		w.t.Fatal(err)
	}
	return raw
}

func (w *world) exchange(status int, code string, change url.Values) tree {
	w.t.Helper()
	f := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {"service"}, "redirect_uri": {callback},
		"client_assertion_type": {assertionType}, "client_assertion": {w.assertion(w.private, nil)}}
	for k, v := range change {
		f[k] = v
	}
	req := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, req)
	if rec.Code != status {
		w.t.Fatalf("/oauth/token answered %d %s, want %d", rec.Code, rec.Body, status)
	}
	return w.parse(rec)
}

// claimsOf checks a token as a client would, with the published keys.
func (w *world) claimsOf(raw string) fields {
	w.t.Helper()
	var set jose.JSONWebKeySet
	if err := json.Unmarshal(w.Do(200, "GET", "/.well-known/jwks.json", "", "").Body.Bytes(), &set); err != nil {
		w.t.Fatal(err)
	}
	token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
	if err != nil {
		w.t.Fatal(err)
	}
	var out fields
	if err := token.Claims(set.Keys[0].Key, &out); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) userinfo(access string) fields {
	w.t.Helper()
	rec := w.Do(200, "GET", "/oidc/userinfo", access, "")
	e, err := jose.ParseEncryptedCompact(rec.Body.String(), []jose.KeyAlgorithm{jose.RSA_OAEP_256}, []jose.ContentEncryption{jose.A256GCM})
	if err != nil {
		w.t.Fatal(err)
	}
	signed, err := e.Decrypt(w.private)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.claimsOf(string(signed))
}

func TestAPersonSignsInAndChoosesWhatTheClientGets(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	answer := w.signIn(person, []string{"name"}, url.Values{"claims_locales": {"en"}, "code_challenge_method": {"S256"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}})
	if answer.Get("state") != "their-state" || answer.Get("iss") != issuer {
		t.Errorf("the client got %v", answer)
	}
	if w.provider.text != "Үйлчилгээ" {
		t.Errorf("the phone showed %q", w.provider.text)
	}
	code := answer.Get("code")
	for why, change := range map[string]url.Values{
		"invalid_assertion_type": {"client_assertion_type": {""}},
		"invalid_input":          {"grant_type": {"password"}},
		"invalid_redirect_uri":   {"redirect_uri": {"https://service.example.mn/other"}, "code_verifier": {verifier}},
		"invalid_transaction":    {"code_verifier": {"another"}},
	} {
		if got := w.exchange(400, code, change).text("error"); got != why {
			t.Errorf("got %s, want %s", got, why)
		}
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	for why, bad := range map[string]string{
		"nobody's signature": "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9." + base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"service"}`)) + ".",
		"another key":        w.assertion(other, nil),
		"another client":     w.assertion(w.private, fields{"sub": "another"}),
		"another audience":   w.assertion(w.private, fields{"aud": "https://example.org"}),
		"run out":            w.assertion(w.private, fields{"exp": time.Now().Add(-5 * time.Minute).Unix()}),
		"good for a year":    w.assertion(w.private, fields{"exp": time.Now().AddDate(1, 0, 0).Unix()}),
	} {
		if got := w.exchange(400, code, url.Values{"client_assertion": {bad}, "code_verifier": {verifier}}).text("error"); got != "invalid_assertion" {
			t.Errorf("%s: %s", why, got)
		}
	}
	tokens := w.exchange(200, code, url.Values{"code_verifier": {verifier}})
	id := w.claimsOf(tokens.text("id_token"))
	if id["iss"] != issuer || id["aud"] != "service" || id["nonce"] != "their-nonce" || id["acr"] != "idbb:acr:static-code" || id["auth_time"] == nil || id["name"] != nil {
		t.Errorf("the id token says %v", id)
	}
	info := w.userinfo(tokens.text("access_token"))
	if info["sub"] != id["sub"] || info["name"] != "Сорил Иргэн" || info["name#en"] != "Soril Irgen" || info["birthdate"] != nil {
		t.Errorf("userinfo says %v", info)
	}
	w.Do(401, "GET", "/oidc/userinfo", "another", "")

	// A code that comes a second time was stolen: the token it gave ends too.
	w.exchange(400, code, url.Values{"code_verifier": {verifier}})
	w.Do(401, "GET", "/oidc/userinfo", tokens.text("access_token"), "")
}

func TestACodeAskedForWithoutAChallengeTakesNoVerifier(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	code := w.signIn(person, nil, nil).Get("code")
	if got := w.exchange(400, code, url.Values{"code_verifier": {strings.Repeat("v", 43)}}).text("error"); got != "invalid_transaction" {
		t.Errorf("got %s", got)
	}
	w.exchange(200, code, nil) // and a service without PKCE goes on as before
}

func TestAnotherRelyingPartyKnowsThePersonByAnotherName(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	sub := func(client string) any {
		code := w.signIn(person, nil, url.Values{"client_id": {client}}).Get("code")
		return w.claimsOf(w.exchange(200, code, url.Values{"client_id": {client},
			"client_assertion": {w.assertion(w.private, fields{"iss": client, "sub": client})}}).text("id_token"))["sub"]
	}
	first, again := sub("service"), sub("service")
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientId": "same-party"}))
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientId": "other-party", "relyingPartyId": "bank"}))
	same, other := sub("same-party"), sub("other-party")
	if first != again || first != same || first == other {
		t.Errorf("%v %v %v %v", first, again, same, other)
	}
}

func (w *world) introspect(token string) tree {
	w.t.Helper()
	req := httptest.NewRequest("POST", "/oauth/introspect", strings.NewReader(url.Values{"token": {token}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+w.key)
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		w.t.Fatalf("introspection answered %d %s", rec.Code, rec.Body)
	}
	return w.parse(rec)
}

func TestTheNumberIsGivenOnlyWithItsScopes(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	plain := w.introspect(w.exchange(200, w.signIn(person, nil, nil).Get("code"), nil).text("access_token"))
	if plain.get("active") != true || plain.get("individual_id") != nil {
		t.Errorf("without the scope: %v", plain.v)
	}
	for name, line := range map[string]string{"esignature": "signs", "registries": "registers"} {
		scope := url.Values{"scope": {"openid " + name}}
		page, _ := w.visit(200, scope)
		for _, other := range []string{"signs", "registers"} {
			if strings.Contains(page.Body.String(), texts["mn"][other]) != (other == line) {
				t.Errorf("with the scope %s the page is wrong about %s", name, other)
			}
		}
		with := w.introspect(w.exchange(200, w.signIn(person, nil, scope).Get("code"), nil).text("access_token"))
		if with.text("individual_id") != person || with.text("sub") != plain.text("sub") || with.text("client_id") != "service" || !slices.Contains(strings.Fields(with.text("scope")), name) {
			t.Errorf("with the scope %s: %v", name, with.v)
		}
	}
	var told int
	if err := w.i.DB().QueryRow(context.Background(), `SELECT count(*) FROM history WHERE action = 'number.given'`).Scan(&told); err != nil || told != 2 {
		t.Errorf("the history says it %d times %v", told, err)
	}
	if w.introspect("another").get("active") != false {
		t.Error("an unknown token is active")
	}
	_, other := w.Key(permVerify)
	w.Do(403, "POST", "/oauth/introspect", other, "")
}

func TestAnInactiveClientsTokenIsNotActive(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	access := w.exchange(200, w.signIn(person, nil, url.Values{"scope": {"openid esignature"}}).Get("code"), nil).text("access_token")
	w.govstack("", "PUT", "/client-mgmt/oidc-client/service", w.profile(fields{"status": "inactive"}))
	w.Do(401, "GET", "/oidc/userinfo", access, "")
	if a := w.introspect(access); a.get("active") != false || a.get("individual_id") != nil {
		t.Errorf("introspection says %v", a.v)
	}
	w.govstack("", "PUT", "/client-mgmt/oidc-client/service", w.profile(fields{"status": "active"}))
	if a := w.introspect(access); a.get("active") != true {
		t.Errorf("of a client put back: %v", a.v)
	}
}

func TestAuthorizeSendsNobodyToAnAddressThatIsNotTheClients(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	for _, change := range []url.Values{{"client_id": {"another"}}, {"redirect_uri": {"https://evil.example.org"}}, {"redirect_uri": {callback + "/more"}}} {
		if rec, _ := w.visit(400, change); rec.Header().Get("Location") != "" {
			t.Errorf("%v goes to %s", change, rec.Header().Get("Location"))
		}
	}
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientId": "finger", "authContextRefs": []string{"idbb:acr:biometrics"}}))
	for want, change := range map[string]url.Values{
		"unsupported_response_type": {"response_type": {"token"}},
		"invalid_scope":             {"scope": {"everything"}},
		"login_required":            {"prompt": {"none"}},
		"invalid_request":           {"client_id": {"finger"}},
	} {
		rec, _ := w.visit(303, change)
		to, _ := url.Parse(rec.Header().Get("Location"))
		if to.Host != "service.example.mn" || to.Query().Get("error") != want || to.Query().Get("state") != "their-state" {
			t.Errorf("%v goes to %s", change, to)
		}
	}
	rec, _ := w.visit(200, url.Values{"ui_locales": {"fr en-GB"}})
	if page := rec.Body.String(); !strings.Contains(page, `lang="en"`) || !strings.Contains(page, "Date of birth") || strings.Contains(page, `value="email"`) {
		t.Errorf("the page is %s", page) // the provider knows no email here
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("the page can be framed: %s", csp)
	}
}

// opened is what a browser gets that says where it will show it.
func opened(h http.Handler, path, dest string) *httptest.ResponseRecorder {
	r, rec := httptest.NewRequest("GET", path, nil), httptest.NewRecorder()
	if dest != "" {
		r.Header.Set("Sec-Fetch-Dest", dest)
	}
	h.ServeHTTP(rec, r)
	return rec
}

// The manifest launches the administration at the same address where a visitor
// gets the page that says how signing in works.
func TestTheAdministrationAndTheFrontPageShareAnAddress(t *testing.T) {
	w := newWorld(t)
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m catalog.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	launch, err := url.Parse(m.External.LaunchURL)
	if err != nil {
		t.Fatal(err)
	}
	// An old browser does not say; it gets the administration, as it always has.
	for dest, want := range map[string]string{"iframe": "/web/block.js", "": "/web/block.js", "document": texts["mn"]["front"]} {
		rec := opened(w.Router, launch.Path, dest)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("shown as %q the address answers %d without %s: %s", dest, rec.Code, want, rec.Body)
		}
		if rec.Header().Get("Vary") != "Sec-Fetch-Dest" {
			t.Errorf("shown as %q the answer may be kept for the other page", dest)
		}
		ancestors := "frame-ancestors https://nexus.example.mn"
		if dest == "document" {
			ancestors = "frame-ancestors 'none'"
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, ancestors) {
			t.Errorf("shown as %q the policy is %s", dest, csp)
		}
	}
	// A block that does not know the platform has no administration to show.
	alone := &identity{Block: &blocksdk.Block{}, settings: settings{issuer: issuer}}
	if rec := opened(http.HandlerFunc(alone.front), "/", ""); !strings.Contains(rec.Body.String(), texts["mn"]["front"]) {
		t.Errorf("without a platform the address answers %d %s", rec.Code, rec.Body)
	}
}

// Every page has its words in both languages, a way to the other one and the
// same policy.
func TestThePagesSpeakBothLanguages(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	for _, words := range texts {
		if len(words) != len(texts["en"]) {
			t.Errorf("one language has %d texts, English %d", len(words), len(texts["en"]))
		}
	}
	for language, other := range map[string]string{"mn": "en", "en": "mn"} {
		front := opened(w.Router, "/?ui_locales="+language, "document")
		wrong, _ := w.visit(400, url.Values{"client_id": {"another"}, "ui_locales": {language}})
		page, _ := w.visit(200, url.Values{"ui_locales": {language}})
		for title, rec := range map[string]*httptest.ResponseRecorder{"front": front, "wrong": wrong, "start": page} {
			body := rec.Body.String()
			for _, want := range []string{`<html lang="` + language + `">`, ">" + texts[language][title] + "</h1>", "ui_locales=" + other, "identity.example.mn", `content="noindex"`} {
				if !strings.Contains(body, want) {
					t.Errorf("the page %s in %s has no %s", title, language, want)
				}
			}
			if csp := rec.Header().Get("Content-Security-Policy"); !strings.HasPrefix(csp, "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self';") {
				t.Errorf("the page %s has the policy %s", title, csp)
			}
		}
	}
	script := w.Do(200, "GET", "/authorize/page.js", "", "").Body.String()
	page, _ := w.visit(200, nil)
	for _, name := range regexp.MustCompile(`main\.dataset\.([a-zA-Z]+)`).FindAllStringSubmatch(script, -1) {
		attribute := "data-" + strings.ToLower(regexp.MustCompile(`([A-Z])`).ReplaceAllString(name[1], "-$1"))
		if name[1] != "state" && !strings.Contains(page.Body.String(), attribute+"=") {
			t.Errorf("the script reads %s, which the page has not got", attribute)
		}
	}
}

// e-ID's button and dialog are the platform's, to the byte, and the page's
// policy takes no style from a script: the dialog's own is a file here.
func TestTheDialogIsThePlatforms(t *testing.T) {
	for _, name := range []string{"eid-login.js", "eid-wordmark.svg", "rings.svg"} {
		theirs, err := os.ReadFile("../../web/public/" + name)
		ours, _ := page.ReadFile("page/" + name)
		if err != nil || !bytes.Equal(theirs, ours) {
			t.Errorf("page/%s is not web/public/%s: copy it (%v)", name, name, err)
		}
	}
	script, _ := page.ReadFile("page/eid-login.js")
	_, rest, _ := strings.Cut(string(script), "var CSS =")
	rest, _, _ = strings.Cut(rest, ";\n")
	var css strings.Builder
	literal := regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)
	if between := strings.Trim(literal.ReplaceAllString(rest, ""), "+ \n"); strings.Trim(between, "+ \n") != "" {
		t.Fatalf("the CSS has more than text: %q", between)
	}
	for _, part := range literal.FindAllString(rest, -1) {
		css.WriteString(strings.ReplaceAll(part[1:len(part)-1], `\'`, "'"))
	}
	if style, _ := page.ReadFile("page/eid-login.css"); css.Len() < 1000 || css.String()+"\n" != string(style) {
		t.Error("page/eid-login.css is not the CSS in eid-login.js")
	}
}

func TestTheDialogSignsSomebodyIn(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	_, b := w.visit(200, nil)
	w.provider.says = waiting
	s := b.post(200, "/authorize/start", fields{"callbackUrl": "https://evil.example/auth/eid/callback"})
	if s.text("state") != "RUNNING" || s.text("device_link_url") == "" || s.text("verification_code") != "12345" || s.text("session_id") == "" || s.text("expires_at") == "" {
		t.Errorf("the dialog gets %v", s)
	}
	if w.provider.callback != issuer+returnPath {
		t.Errorf("the application comes back to %q", w.provider.callback)
	}
	if s := b.post(200, "/authorize/qr", fields{"session_id": "x"}); s.text("device_link_url") == "" {
		t.Errorf("the next code is %v", s)
	}
	// The return page finds the sign-in again, in this browser only.
	b.post(204, "/authorize/return", fields{"session": "s", "proof": "p"})
	path := "/authorize/continue?transaction=" + b.id
	if rec := opened(w.Router, path, "document"); rec.Code != 404 {
		t.Errorf("another browser goes on with the sign-in: %d", rec.Code)
	}
	r := httptest.NewRequest("GET", path, nil)
	for _, c := range b.cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), b.id) {
		t.Errorf("going on: %d", rec.Code)
	}
	if rec := opened(w.Router, returnPath+"?sessionId=s&userChallengeVerifier=v", "document"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="returning"`) {
		t.Errorf("the return page: %d", rec.Code)
	}
	w.provider.says = approved
	if s := b.post(200, "/authorize/status", fields{"session_id": "x"}); s.text("state") != "COMPLETE" || s.text("status") != "consent" {
		t.Errorf("approved: %v", s)
	}
	if s := b.post(200, "/authorize/start", fields{"national_id": "100000000099"}); s.text("state") != "RUNNING" || s.get("device_link_url") != nil {
		t.Errorf("a number: %v", s)
	}
}

func TestThePageIsOnlyItsBrowsers(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	_, b := w.visit(200, nil)
	thief := &browser{w, b.id, nil}
	thief.post(404, "/authorize/start", fields{"individualId": person})
	b.post(409, "/authorize/consent", fields{"accept": true})
	b.post(200, "/authorize/start", fields{"individualId": person})
	b.post(200, "/authorize/status", fields{})
	thief.post(404, "/authorize/consent", fields{"accept": true})
	b.post(400, "/authorize/consent", fields{"accept": true, "claims": []string{"gender"}})
	to := b.post(200, "/authorize/consent", fields{"accept": false}).text("goto")
	if u, _ := url.Parse(to); u.Query().Get("error") != "access_denied" || u.Query().Get("code") != "" {
		t.Errorf("sent to %s", to)
	}
	b.post(404, "/authorize/status", fields{})
}

func TestARefusalOnThePhoneIsShown(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	for says, want := range map[outcome]string{refused: "refused", expired: "expired"} {
		w.provider.says = says
		_, b := w.visit(200, nil)
		b.post(200, "/authorize/start", fields{"individualId": person})
		if s := b.post(200, "/authorize/status", fields{}).text("status"); s != want {
			t.Errorf("the page says %s, want %s", s, want)
		}
		b.post(409, "/authorize/consent", fields{"accept": true})
	}
}

func TestNobodyLearnsWhoIsRegistered(t *testing.T) {
	w := newWorld(t)
	w.provider.says = waiting
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	_, b := w.visit(200, nil)
	b.post(200, "/authorize/start", fields{"individualId": person})
	real := b.post(200, "/authorize/status", fields{})
	b.post(200, "/authorize/start", fields{"individualId": "100000000099"})
	made := b.post(200, "/authorize/status", fields{})
	if real.text("status") != made.text("status") || len(real.text("code")) != len(made.text("code")) {
		t.Errorf("%v and %v", real.v, made.v)
	}
	if w.provider.asks != 1 {
		t.Errorf("%d phones rang", w.provider.asks)
	}
	// And a phone does not ring for ever.
	for range asksInTenMinutes - 1 {
		b.post(200, "/authorize/start", fields{"individualId": person})
	}
	b.post(429, "/authorize/start", fields{"individualId": person})
}

func (w *world) count(sql string, args ...any) (n int) {
	w.t.Helper()
	if err := w.DB().QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestStartingOverDoesNotRingThePhoneMoreOften(t *testing.T) {
	w := newWorld(t)
	w.provider.says = waiting
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	for n := range asksInTenMinutes + 2 {
		_, b := w.visit(200, nil)
		status := 200
		if n >= asksInTenMinutes {
			status = 429
		}
		b.post(status, "/authorize/start", fields{"individualId": person})
		if to := b.post(200, "/authorize/consent", fields{"accept": false}).text("goto"); !strings.Contains(to, "error=access_denied") {
			t.Errorf("sent to %s", to)
		}
		b.post(404, "/authorize/consent", fields{"accept": false})
	}
	// Nor does the end of the page's quarter of an hour.
	if _, err := w.DB().Exec(context.Background(), `UPDATE transactions SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if err := w.i.clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, b := w.visit(200, nil)
	b.post(429, "/authorize/start", fields{"individualId": person})
	if w.provider.asks != asksInTenMinutes {
		t.Errorf("the phone rang %d times", w.provider.asks)
	}
	if _, err := w.DB().Exec(context.Background(), `UPDATE transactions SET expires_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	if err := w.i.clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM transactions) + (SELECT count(*) FROM attempts)`); n != 0 {
		t.Errorf("%d rows are kept for ever", n)
	}
}

// ringing is a provider that takes its time to reach a phone.
type ringing struct {
	*scripted
	rang  atomic.Int32
	while func(context.Context) error // what happens meanwhile
}

func (p *ringing) ring(ctx context.Context) error {
	p.rang.Add(1)
	if p.while != nil {
		return p.while(ctx)
	}
	time.Sleep(100 * time.Millisecond)
	return nil
}

func (p *ringing) ask(ctx context.Context, id, _ string) (begun, error) {
	return p.begin(id), p.ring(ctx)
}

func (p *ringing) answer(ctx context.Context, _, _ string, _ challenge) (*evidence, error) {
	if err := p.ring(ctx); err != nil {
		return nil, err
	}
	return nil, errNotProven
}

// send is for requests at the same time, which must not end the test themselves.
func (b *browser) send(ctx context.Context, path, body string) int {
	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, c := range b.cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	b.Router.ServeHTTP(rec, req)
	return rec.Code
}

func onThePage(b *browser) (path, body string) {
	return "/authorize/start", `{"transactionId":"` + b.id + `","individualId":"` + person + `"}`
}

func byTheWallet(b *browser) (path, body string) {
	_, linkedID := b.wallet(b)
	return "/linked-authorization/authenticate", `{"requestTime":"2026-12-22T09:00:00Z","request":{"linkedTransactionId":"` + linkedID +
		`","individualId":"` + person + `","challengeList":[{"authFactorType":"WLA"}]}}`
}

func TestAsksAtTheSameTimeAreCounted(t *testing.T) {
	for name, way := range map[string]func(*browser) (string, string){"on the page": onThePage, "by the wallet": byTheWallet} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			p := &ringing{scripted: w.provider}
			w.i.provider = p
			w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
			var all sync.WaitGroup
			for range 3 * asksInTenMinutes {
				_, b := w.visit(200, nil)
				path, body := way(b)
				all.Go(func() { b.send(context.Background(), path, body) })
			}
			all.Wait()
			if n := p.rang.Load(); n != asksInTenMinutes {
				t.Errorf("the phone rang %d times", n)
			}
		})
	}
	t.Run("of one page", func(t *testing.T) {
		w := newWorld(t)
		w.i.provider = &ringing{scripted: w.provider}
		w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
		_, b := w.visit(200, nil)
		var all sync.WaitGroup
		for n := range 3 * attemptsOnPage {
			all.Go(func() {
				b.send(context.Background(), "/authorize/start", fmt.Sprintf(`{"transactionId":"%s","individualId":"1000000001%02d"}`, b.id, n))
			})
		}
		all.Wait()
		if n := w.count(`SELECT count(*) FROM attempts`); n != attemptsOnPage {
			t.Errorf("one page asked %d times", n)
		}
	})
}

func TestAProvidersOutageIsNotCounted(t *testing.T) {
	for name, way := range map[string]func(*browser) (string, string){"on the page": onThePage, "by the wallet": byTheWallet} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			p := &ringing{scripted: w.provider, while: func(context.Context) error {
				if n := w.DB().Stat().AcquiredConns(); n != 0 {
					t.Errorf("%d connections wait for the provider", n)
				}
				return errors.New("eidmongolia.mn is down")
			}}
			w.i.provider = p
			w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
			for range asksInTenMinutes + 1 {
				_, b := w.visit(200, nil)
				path, body := way(b)
				if code := b.send(context.Background(), path, body); code != 500 {
					t.Errorf("answered %d", code)
				}
				if s := b.post(200, "/authorize/status", fields{}).text("status"); s != "none" && s != "waiting" {
					t.Errorf("the page says %s", s)
				}
			}
			if n := w.count(`SELECT count(*) FROM attempts WHERE target_print IS NOT NULL`); n != 0 {
				t.Errorf("%d asks were counted", n)
			}

			// But whoever goes away while the phone rings has rung it.
			for range asksInTenMinutes + 1 {
				ctx, leave := context.WithCancel(context.Background())
				p.while = func(ctx context.Context) error { leave(); return ctx.Err() }
				_, b := w.visit(200, nil)
				path, body := way(b)
				b.send(ctx, path, body)
			}
			if n := p.rang.Load(); n != asksInTenMinutes+1+asksInTenMinutes {
				t.Errorf("the provider was asked %d times", n)
			}
		})
	}
}

func TestNothingIsKeptOfThePersonAfterARefusal(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	kept := func() int { return w.count(`SELECT count(attributes) + count(provider_state) FROM attempts`) }
	_, b := w.visit(200, nil)
	b.post(200, "/authorize/start", fields{"individualId": person})
	b.post(200, "/authorize/status", fields{})
	b.post(200, "/authorize/start", fields{"individualId": person})
	if kept() != 2 {
		t.Fatalf("the page has %d", kept())
	}
	b.post(200, "/authorize/consent", fields{"accept": false})
	if n := kept(); n != 0 {
		t.Errorf("after a refusal %d are kept", n)
	}
	// And when the person just goes away.
	_, b = w.visit(200, nil)
	b.post(200, "/authorize/start", fields{"individualId": person})
	b.post(200, "/authorize/status", fields{})
	if _, err := w.DB().Exec(context.Background(), `UPDATE transactions SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if err := w.i.clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := kept(); n != 0 {
		t.Errorf("after the page's time %d are kept", n)
	}
}

func TestTheLimitTellsNobodyWhoIsRegistered(t *testing.T) {
	w := newWorld(t)
	v := "/verifications/" + w.verify(person).text("id")
	for _, name := range []string{"phone:99112233", "email:soril@example.mn"} {
		w.do(201, "POST", v+"/aliases", fields{"alias": name})
	}
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	w.provider.says, w.provider.asks = waiting, 0
	ask := func(status int, name string) {
		t.Helper()
		_, b := w.visit(200, nil)
		if s := b.post(status, "/authorize/start", fields{"individualId": name}); status == 200 && (s.text("status") != "waiting" || len(s.text("code")) != 5) {
			t.Errorf("for %q the page has %v", name, s.v)
		}
	}
	for _, name := range []string{"phone:99112233", "phone:88112233"} { // theirs, and nobody's
		for n := range asksInTenMinutes {
			ask(200, []string{name, " " + name, strings.ToUpper(name)}[n%3])
		}
		ask(429, name)
	}
	// Nor does it say that two names are one person's. The phone is left alone.
	for _, name := range []string{"email:soril@example.mn", "email:other@example.mn", person} {
		for range asksInTenMinutes {
			ask(200, name)
		}
		ask(429, name)
	}
	if w.provider.asks != asksInTenMinutes {
		t.Errorf("the phone rang %d times", w.provider.asks)
	}
	// By the wallet's way a try that is not made looks like one that failed.
	w.exec(`UPDATE attempts SET created_at = now() - interval '11 minutes' WHERE asked_print = $1`, w.i.print("national", "email:soril@example.mn"))
	for _, name := range []string{"email:soril@example.mn", "email:nobody@example.mn"} {
		_, b := w.visit(200, nil)
		_, linkedID := w.wallet(b)
		for n := range triesInAll + 1 {
			want := "auth_failed"
			if n == triesInAll {
				want = "invalid_transaction_id"
			}
			w.govstack(want, "POST", "/linked-authorization/authenticate", fields{"linkedTransactionId": linkedID, "individualId": name,
				"challengeList": []fields{{"authFactorType": "PIN", "challenge": "password"}}})
		}
	}
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.DB().Exec(context.Background(), sql, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) wallet(b *browser) (code, linkedID string) {
	w.t.Helper()
	code = w.linkUI(200, "", "/linked-authorization/link-code", fields{"transactionId": b.id}).text("response", "linkCode")
	linkedID = w.govstack("", "POST", "/linked-authorization/link-transaction", fields{"linkCode": code}).text("response", "linkTransactionId")
	return code, linkedID
}

func (w *world) linkUI(status int, want, path string, request fields) tree {
	w.t.Helper()
	raw, _ := json.Marshal(fields{"requestTime": time.Now().UTC().Format(time.RFC3339), "request": request})
	req := httptest.NewRequest("POST", path, strings.NewReader(string(raw)))
	if status != 403 {
		req.Header.Set(headerXSRF, "1")
	}
	req.AddCookie(&http.Cookie{Name: cookieXSRF, Value: "1"})
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, req)
	if rec.Code != status {
		w.t.Fatalf("%s answered %d %s", path, rec.Code, rec.Body)
	}
	a := w.parse(rec)
	if status == 200 {
		if list := a.get("errors").([]any); len(list) > 0 && list[0].(map[string]any)["errorCode"] != want || len(list) == 0 && want != "" {
			w.t.Fatalf("%s answered %v, want %q", path, list, want)
		}
	}
	return a
}

func TestAWalletSignsThePersonIn(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	_, b := w.visit(200, nil)
	w.linkUI(403, "", "/linked-authorization/link-code", fields{"transactionId": b.id})
	code, linkedID := w.wallet(b)
	w.govstack("invalid_link_code", "POST", "/linked-authorization/link-transaction", fields{"linkCode": code})
	if s := w.linkUI(200, "", "/linked-authorization/link-status", fields{"transactionId": b.id, "linkCode": code}).text("response", "linkStatus"); s != "LINKED" {
		t.Errorf("the status is %s", s)
	}
	pin := func(p string) []fields {
		return []fields{{"authFactorType": "PIN", "challenge": p, "format": "alpha-numeric"}}
	}
	signIn, consent := "/linked-authorization/authenticate", "/linked-authorization/consent"
	w.govstack("invalid_transaction", "POST", consent, fields{"linkedTransactionId": linkedID})
	w.govstack("invalid_identifier", "POST", signIn, fields{"linkedTransactionId": linkedID, "challengeList": pin("password")})
	w.govstack("invalid_no_of_challenges", "POST", signIn, fields{"linkedTransactionId": linkedID, "individualId": person})
	w.govstack("auth_failed", "POST", signIn, fields{"linkedTransactionId": linkedID, "individualId": person, "challengeList": pin("0000")})
	w.govstack("", "POST", signIn, fields{"linkedTransactionId": linkedID, "individualId": person, "challengeList": pin("password")})
	w.govstack("invalid_transaction_id", "POST", signIn, fields{"linkedTransactionId": linkedID, "individualId": person, "challengeList": pin("password")})
	w.govstack("invalid_accepted_claim", "POST", consent, fields{"linkedTransactionId": linkedID, "acceptedClaims": []string{"gender"}})
	w.govstack("invalid_permitted_scope", "POST", consent, fields{"linkedTransactionId": linkedID, "permittedAuthorizeScopes": []string{"email"}})
	// Nobody else's consent page can end what the wallet began.
	b.post(409, "/authorize/consent", fields{"accept": true})
	w.govstack("", "POST", consent, fields{"linkedTransactionId": linkedID, "permittedAuthorizeScopes": []string{"openid"}, "acceptedClaims": []string{"birthdate"}})
	done := w.linkUI(200, "", "/linked-authorization/link-auth-code", fields{"transactionId": b.id, "linkedCode": code})
	info := w.userinfo(w.exchange(200, done.text("response", "code"), nil).text("access_token"))
	if info["birthdate"] != "1990-05-17" || info["name"] != nil || done.text("response", "redirectUri") != callback {
		t.Errorf("%v %v", done.v, info)
	}
	w.linkUI(200, "invalid_transaction_id", "/linked-authorization/link-auth-code", fields{"transactionId": b.id, "linkedCode": code})
}

func TestAPINIsNotGuessed(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	try := func(want string, linkedID, pin string) {
		t.Helper()
		w.govstack(want, "POST", "/linked-authorization/authenticate", fields{"linkedTransactionId": linkedID, "individualId": person,
			"challengeList": []fields{{"authFactorType": "PIN", "challenge": pin}}})
	}
	_, b := w.visit(200, nil)
	_, first := w.wallet(b)
	for range triesInAll {
		try("auth_failed", first, "0000")
	}
	try("invalid_transaction_id", first, "password")
	_, b = w.visit(200, nil) // starting over does not help for long
	_, second := w.wallet(b)
	try("auth_failed", second, "0000")
	try("auth_failed", second, "0000")
	try("auth_failed", second, "password")
}

func TestThePageCanShowAWalletsCode(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	_, b := w.visit(200, nil)
	if s := b.post(200, "/authorize/start", fields{"wallet": true}); !strings.HasPrefix(s.text("qr"), "data:image/png;base64,") {
		t.Errorf("%v", s.v)
	}
	_, linkedID := w.wallet(b)
	w.govstack("auth_failed", "POST", "/linked-authorization/authenticate", fields{"linkedTransactionId": linkedID, "individualId": person,
		"challengeList": []fields{{"authFactorType": "PIN", "challenge": "0000"}}})
	if s := b.post(200, "/authorize/status", fields{}).text("status"); s != "waiting" {
		t.Errorf("after a mistyped PIN the page says %s", s)
	}
	w.govstack("", "POST", "/linked-authorization/authenticate", fields{"linkedTransactionId": linkedID, "individualId": person,
		"challengeList": []fields{{"authFactorType": "PIN", "challenge": "password"}}})
	if s := b.post(200, "/authorize/status", fields{}).text("status"); s != "waiting" {
		t.Errorf("before the wallet's consent the page says %s", s)
	}
	w.govstack("", "POST", "/linked-authorization/consent", fields{"linkedTransactionId": linkedID})
	if to := b.post(200, "/authorize/status", fields{}).text("goto"); !strings.HasPrefix(to, callback+"?code=") {
		t.Errorf("sent to %s", to)
	}
}

func (w *world) verify(who string, checks ...fields) tree {
	w.t.Helper()
	id := w.do(201, "POST", "/verifications", fields{"individualId": who, "purpose": "Бүртгэл", "checks": checks}).text("id")
	return w.do(200, "GET", "/verifications/"+id, nil)
}

func TestAQuestionIsAnsweredWithYesOrNo(t *testing.T) {
	w := newWorld(t)
	questions := []fields{{"attribute": "age", "atLeast": 18}, {"attribute": "age", "below": 18}, {"attribute": "name", "equals": "сорил  иргэн"},
		{"attribute": "given_name", "equals": "Irgen"}, {"attribute": "gender", "equals": "male"}, {"attribute": "phone_number", "equals": "99112233"}}
	v := w.verify(person, questions...)
	if raw, _ := json.Marshal(v.get("answers")); string(raw) != "[true,false,true,true,false,null]" || v.text("status") != "approved" {
		t.Errorf("%v", v.v)
	}
	if w.provider.text != "A system: Бүртгэл" {
		t.Errorf("the phone showed %q", w.provider.text)
	}
	if raw, _ := json.Marshal(v.v); strings.Contains(string(raw), "1990") || strings.Contains(string(raw), "Сорил") {
		t.Errorf("the answer has the attributes: %s", raw)
	}
	if raw, _ := json.Marshal(w.verify(child, questions[:2]...).get("answers")); string(raw) != "[false,true]" {
		t.Errorf("of a child: %s", raw)
	}
	_, other := w.Key(permVerify)
	w.as(other, 404, "GET", "/verifications/"+v.text("id"), nil)
	for _, bad := range []fields{{"attribute": "age", "equals": "36"}, {"attribute": "register", "equals": "1"}, {"attribute": "name"}} {
		w.do(400, "POST", "/verifications", fields{"individualId": person, "purpose": "x", "checks": []fields{bad}})
	}
	w.do(400, "POST", "/verifications", fields{"individualId": person, "purpose": strings.Repeat("x", 60)})
	w.provider.says = refused
	if s := w.verify(child).text("status"); s != "refused" {
		t.Errorf("a refusal is %s", s)
	}
	// Without a number whoever scans the code answers.
	w.provider.says = waiting
	if v := w.do(201, "POST", "/verifications", fields{"purpose": "x"}); v.text("qrLink") == "" {
		t.Errorf("%v", v.v)
	}
}

func TestSomebodyElsesApprovalDoesNotCount(t *testing.T) {
	w := newWorld(t)
	w.provider.who = &evidence{id: child, attributes: testPeople[child].attributes}
	if s := w.verify(person).text("status"); s != "refused" {
		t.Errorf("another person's approval is %s", s)
	}
}

func TestAPersonHasVirtualIDsAndAliases(t *testing.T) {
	w := newWorld(t)
	v := "/verifications/" + w.verify(person).text("id")
	made := w.do(201, "POST", v+"/virtual-ids", fields{"days": 30})
	w.do(201, "POST", v+"/aliases", fields{"alias": "phone:99112233"})
	w.do(400, "POST", v+"/aliases", fields{"alias": "99112233"})
	subject := w.do(200, "GET", v, nil).text("subject")
	for _, name := range []string{made.text("virtualId"), "phone:99112233"} {
		if got := w.verify(name); got.text("status") != "approved" || got.text("subject") != subject {
			t.Errorf("%s is %v", name, got.v)
		}
	}
	// An alias is one person's.
	other := "/verifications/" + w.verify(child).text("id")
	w.do(409, "POST", other+"/aliases", fields{"alias": "PHONE:99112233"})
	w.do(404, "DELETE", other+"/virtual-ids/"+made.text("id"), nil)

	list := w.do(200, "GET", v+"/aliases", nil).get("aliases").([]any)
	w.do(204, "DELETE", v+"/virtual-ids/"+made.text("id"), nil)
	w.do(204, "DELETE", v+"/aliases/"+list[0].(map[string]any)["id"].(string), nil)
	w.do(404, "DELETE", v+"/virtual-ids/"+made.text("id"), nil)
	if n := len(w.do(200, "GET", v+"/virtual-ids", nil).get("virtualIds").([]any)); n != 0 {
		t.Errorf("%d are left", n)
	}
	w.provider.asks = 0
	for _, name := range []string{made.text("virtualId"), "phone:99112233"} {
		if got := w.verify(name); got.text("status") != "waiting" || w.provider.asks != 0 {
			t.Errorf("a revoked %s is %v", name, got.v)
		}
	}
}

func TestOnlyAPersonWhoIsThereIsManaged(t *testing.T) {
	w := newWorld(t)
	v := w.verify(person).text("id")
	_, other := w.Key(permLink, permVerify)
	w.as(other, 403, "GET", "/verifications/"+v+"/history", nil)
	w.do(200, "GET", "/verifications/"+v+"/history", nil)
	if _, err := w.DB().Exec(context.Background(), `UPDATE attempts SET authenticated_at = now() - interval '11 minutes'`); err != nil {
		t.Fatal(err)
	}
	w.do(403, "GET", "/verifications/"+v+"/history", nil)
}

func TestAnExternalIdentityIsLinkedAndUnlinked(t *testing.T) {
	w := newWorld(t)
	v := "/verifications/" + w.verify(person).text("id")
	bank := fields{"issuer": "https://bank.example.mn", "subject": "customer-7", "assurance": "low"}
	made := w.do(201, "POST", v+"/external-identities", bank)
	if made.get("weaker") != true {
		t.Errorf("a low assurance is not flagged: %v", made.v)
	}
	w.do(409, "POST", v+"/external-identities", bank)
	w.do(400, "POST", v+"/external-identities", fields{"issuer": "https://bank.example.mn", "subject": "x", "assurance": "certain"})
	if n := len(w.do(200, "GET", v+"/external-identities", nil).get("externalIdentities").([]any)); n != 1 {
		t.Errorf("%d are linked", n)
	}
	w.do(204, "DELETE", v+"/external-identities/"+made.text("id"), nil)
	w.do(201, "POST", v+"/external-identities", bank)
	// It is no way in: nobody is asked by it.
	if got := w.verify("customer-7"); got.text("status") != "waiting" {
		t.Errorf("%v", got.v)
	}
}

// events are those of a kind that somebody is to be told of.
func (w *world) events(kind string) []string {
	w.t.Helper()
	rows, err := w.DB().Query(context.Background(), `SELECT h.id::text FROM history h WHERE h.action = $1 AND EXISTS (SELECT FROM block_events WHERE type = $1)`, kind)
	if err != nil {
		w.t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		w.t.Fatal(err)
	}
	return ids
}

func TestSystemsAreToldOfWhatChangesForPeopleTheyKnow(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/webhooks", fields{"url": "https://example.mn/hook", "events": []string{eventCreated, eventUpdated, eventDisabled}})
	subject := w.verify(person).text("subject")
	w.provider.who = &evidence{id: person, attributes: map[string]string{"name": "Шинэ Нэр", "birthdate": "1990-05-17"}}
	w.verify(person)
	w.do(204, "POST", "/administration/status", fields{"individualId": person, "status": "disabled", "evidence": "Шийдвэр 12"})

	_, stranger := w.Key(blocksdk.PermWebhooks)
	for _, kind := range []string{eventCreated, eventUpdated, eventDisabled} {
		ids := w.events(kind)
		if len(ids) != 1 {
			t.Fatalf("%d events of %s", len(ids), kind)
		}
		e := w.do(200, "GET", "/identity-events/"+ids[0], nil)
		if s := e.get("subjects").([]any)[0].(map[string]any)["subject"]; e.text("type") != kind || s != subject {
			t.Errorf("%v", e.v)
		}
		if raw, _ := json.Marshal(e.v); kind == eventUpdated && !strings.Contains(string(raw), `"name"`) || strings.Contains(string(raw), "Шинэ") {
			t.Errorf("an update says %s", raw)
		}
		w.as(stranger, 404, "GET", "/identity-events/"+ids[0], nil)
	}
}

func TestADisabledIdentityVerifiesNothing(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	access := w.exchange(200, w.signIn(person, nil, nil).Get("code"), nil).text("access_token")
	id := w.verify(person).text("id")
	set := fields{"individualId": person, "status": "disabled", "evidence": "Decision 12"}
	w.do(400, "POST", "/administration/status", fields{"individualId": person, "status": "disabled"})
	w.do(404, "POST", "/administration/status", fields{"individualId": child, "status": "disabled", "evidence": "x"})
	w.do(204, "POST", "/administration/status", set)
	w.do(204, "POST", "/administration/status", set)
	w.Do(401, "GET", "/oidc/userinfo", access, "")
	w.do(403, "GET", "/verifications/"+id+"/history", nil)
	if s := w.verify(person).text("status"); s != "waiting" {
		t.Errorf("a disabled identity is %s", s)
	}
	// Not even when the person comes by a QR code.
	w.provider.who = &evidence{id: person}
	if s := w.verify("").text("status"); s != "refused" {
		t.Errorf("a disabled identity is %s", s)
	}
	w.provider.who = nil
	w.do(204, "POST", "/administration/status", fields{"individualId": person, "status": "active", "evidence": "Decision 13"})
	if s := w.verify(person).text("status"); s != "approved" {
		t.Errorf("an identity put back is %s", s)
	}
}

func TestAnIdentitysHistoryIsKeptAndReadWithAReason(t *testing.T) {
	w := newWorld(t)
	w.verify(person, fields{"attribute": "age", "atLeast": 18})
	w.do(400, "POST", "/administration/history", fields{"individualId": person})
	raw, _ := json.Marshal(w.do(200, "POST", "/administration/history", fields{"individualId": person, "reason": "Case 5"}).v)
	for _, want := range []string{"identity.created", "identity.verified", "Бүртгэл", "history.read", "Case 5"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the history has no %s: %s", want, raw)
		}
	}
	if _, err := w.DB().Exec(context.Background(), `DELETE FROM history`); err == nil {
		t.Error("history was deleted")
	}
	_, other := w.Key(permVerify, permLink, permManage, permClients)
	w.as(other, 403, "POST", "/administration/history", fields{"individualId": person, "reason": "x"})
}

// What the database has of a person is unreadable, and what a sign-in needed is
// gone when it is over.
func TestThePersonIsNotReadableInTheDatabase(t *testing.T) {
	w := newWorld(t)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	code := w.signIn(person, []string{"name", "birthdate"}, nil).Get("code")
	v := "/verifications/" + w.verify(person, fields{"attribute": "name", "equals": "Сорил Иргэн"}).text("id")
	virtual := w.do(201, "POST", v+"/virtual-ids", fields{}).text("virtualId")
	w.do(201, "POST", v+"/aliases", fields{"alias": "email:soril@example.mn"})
	var everything string
	if err := w.DB().QueryRow(context.Background(), `SELECT string_agg(x, ' ') FROM (
		SELECT row_to_json(t)::text x FROM people t UNION ALL SELECT row_to_json(t)::text FROM attempts t UNION ALL SELECT row_to_json(t)::text FROM grants t
		UNION ALL SELECT row_to_json(t)::text FROM transactions t UNION ALL SELECT row_to_json(t)::text FROM history t UNION ALL SELECT row_to_json(t)::text FROM virtual_ids t
		UNION ALL SELECT row_to_json(t)::text FROM aliases t UNION ALL SELECT row_to_json(t)::text FROM block_audit t) all_of_it`).Scan(&everything); err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{person, "Сорил", "Soril", "1990-05-17", code, virtual, "soril@"} {
		if strings.Contains(everything, private) {
			t.Errorf("%q can be read in the database", private)
		}
	}
	if _, err := w.DB().Exec(context.Background(), `UPDATE grants SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if err := w.i.clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := w.DB().QueryRow(context.Background(), `SELECT (SELECT count(*) FROM grants) + (SELECT count(attributes) FROM attempts)`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d rows with attributes are left %v", left, err)
	}
}

func TestMadeUpPeopleAreOnlyForTests(t *testing.T) {
	t.Setenv("IDENTITY_ISSUER", issuer)
	t.Setenv("IDENTITY_PROVIDER", "test")
	for environment, ok := range map[string]bool{"": false, "production": false, "staging": false, "test": true, "development": true} {
		t.Setenv("ENVIRONMENT", environment)
		if _, err := settingsFromEnv(); (err == nil) != ok {
			t.Errorf("ENVIRONMENT=%q: %v", environment, err)
		}
	}
	t.Setenv("ENVIRONMENT", "")
	t.Setenv("IDENTITY_PROVIDER", "")
	t.Setenv("EID_RP_UUID", "00000000-0000-4000-8000-000000000001")
	t.Setenv("EID_RP_NAME", "Test")
	t.Setenv("EID_RP_SECRET", "rp_sk_test")
	if _, err := settingsFromEnv(); err != nil {
		t.Error(err)
	}
	t.Setenv("IDENTITY_ISSUER", "http://identity.example.mn")
	if _, err := settingsFromEnv(); err == nil {
		t.Error("an address without TLS was taken")
	}
}

// Only a developer's own computer says which made-up number signs in.
func TestTheNoticeIsOnlyAtHome(t *testing.T) {
	for _, c := range []struct {
		issuer, provider string
		shown            bool
	}{
		{"http://localhost:8090", "test", true},
		{"http://127.0.0.1:8090", "test", true},
		{"http://localhost:8090", "", false},
		{"https://sso.example.mn", "test", false},
	} {
		t.Setenv("IDENTITY_PROVIDER", c.provider)
		i := &identity{Block: &blocksdk.Block{}, settings: settings{issuer: c.issuer}}
		rec := opened(http.HandlerFunc(i.front), "/", "document")
		if got := strings.Contains(rec.Body.String(), texts["mn"]["local"]); got != c.shown {
			t.Errorf("%s with the provider %q: shown is %t", c.issuer, c.provider, got)
		}
	}
}
