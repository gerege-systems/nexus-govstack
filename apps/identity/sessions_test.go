package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
)

const (
	clientSecret = "a-random-secret-of-software-that-has-no-key-0123456789"
	verifier     = "vvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvv"
)

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// software is registered with a secret, as an ordinary program is.
func (w *world) software(id string, change fields) {
	w.t.Helper()
	f := w.profile(fields{"clientId": id, "clientName": id, "redirectUris": []string{"https://" + id + ".example.mn/callback"},
		"clientAuthMethods": []string{"client_secret_basic", "client_secret_post"}, "clientSecret": clientSecret, "userClaims": []string{"name"}})
	delete(f, "publicKey")
	for k, v := range change {
		f[k] = v
	}
	w.govstack("", "POST", "/client-mgmt/oidc-client", f)
}

// person's browser, which keeps its cookies.
type jar struct {
	*world
	cookies map[string]*http.Cookie
	agent   string
}

func (w *world) newJar() *jar { return &jar{world: w, cookies: map[string]*http.Cookie{}} }

func (j *jar) send(method, path string, form url.Values, body any) *httptest.ResponseRecorder {
	var reader *strings.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	} else {
		raw, _ := json.Marshal(body)
		reader = strings.NewReader(string(raw))
	}
	r := httptest.NewRequest(method, path, reader)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Sec-Fetch-Dest", "document")
	r.Header.Set("User-Agent", j.agent)
	for _, c := range j.cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	j.Router.ServeHTTP(rec, r)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(j.cookies, c.Name)
		} else {
			j.cookies[c.Name] = c
		}
	}
	return rec
}

func (j *jar) open(client string, change url.Values) *httptest.ResponseRecorder {
	q := url.Values{"client_id": {client}, "redirect_uri": {"https://" + client + ".example.mn/callback"}, "response_type": {"code"}, "scope": {"openid"},
		"claims": {`{"userinfo":{"name":{"essential":true}}}`}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"}}
	for k, v := range change {
		q[k] = v
	}
	return j.send("GET", "/authorize?"+q.Encode(), nil, nil)
}

func (j *jar) page(rec *httptest.ResponseRecorder, path string, body fields) tree {
	j.t.Helper()
	_, rest, _ := strings.Cut(rec.Body.String(), `data-transaction="`)
	id, _, _ := strings.Cut(rest, `"`)
	body["transactionId"] = id
	answer := j.send("POST", path, nil, body)
	if answer.Code != 200 {
		j.t.Fatalf("%s answered %d %s", path, answer.Code, answer.Body)
	}
	return j.parse(answer)
}

// signIn goes the whole way: the phone, and then what the client gets.
func (j *jar) signIn(client string) {
	j.t.Helper()
	page := j.open(client, nil)
	j.page(page, "/authorize/start", fields{"individualId": person})
	switch s := j.page(page, "/authorize/status", fields{}).text("status"); s {
	case "done": // agreed to before
	case "consent":
		j.page(page, "/authorize/consent", fields{"accept": true, "claims": []string{"name"}})
	default:
		j.t.Fatalf("the page says %s", s)
	}
}

func answerOf(t *testing.T, rec *httptest.ResponseRecorder) url.Values {
	t.Helper()
	to, err := url.Parse(rec.Header().Get("Location"))
	if rec.Code != 303 || err != nil {
		t.Fatalf("answered %d %s, not sent back", rec.Code, rec.Header().Get("Location"))
	}
	return to.Query()
}

func (w *world) redeem(status int, client, code string, change url.Values, basic string) tree {
	w.t.Helper()
	f := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {"https://" + client + ".example.mn/callback"}, "code_verifier": {verifier}}
	for k, v := range change {
		f[k] = v
	}
	r := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if basic != "" {
		r.SetBasicAuth(client, basic)
	}
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, r)
	if rec.Code != status {
		w.t.Fatalf("/oauth/token answered %d %s, want %d", rec.Code, rec.Body, status)
	}
	return w.parse(rec)
}

func TestThePhoneIsAskedOnceForAllServices(t *testing.T) {
	w := newWorld(t)
	w.software("git", nil)
	w.software("drive", nil)
	j := w.newJar()
	j.signIn("git")
	asks := w.provider.asks

	// Another service: who it is, is known; what it gets is asked once.
	page := j.open("drive", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), texts["mn"]["somebody"]) {
		t.Fatalf("the page is %d %s", page.Code, page.Body)
	}
	if e := answerOf(t, j.open("drive", url.Values{"prompt": {"none"}})).Get("error"); e != "consent_required" {
		t.Errorf("without a question: %s", e)
	}
	if s := j.page(page, "/authorize/status", fields{}).text("status"); s != "consent" {
		t.Fatalf("the page says %s", s)
	}
	j.page(page, "/authorize/consent", fields{"accept": true, "claims": []string{"name"}})

	// And then neither.
	for _, prompt := range []string{"", "none"} {
		for _, client := range []string{"git", "drive"} {
			code := answerOf(t, j.open(client, url.Values{"prompt": {prompt}})).Get("code")
			tokens := w.redeem(200, client, code, nil, clientSecret)
			var info fields
			_ = json.Unmarshal(w.Do(200, "GET", "/oidc/userinfo", tokens.text("access_token"), "").Body.Bytes(), &info)
			if info["name"] != "Сорил Иргэн" || info["sub"] != w.claimsOf(tokens.text("id_token"))["sub"] || info["individual_id"] != nil {
				t.Errorf("userinfo says %v", info)
			}
		}
	}
	if w.provider.asks != asks {
		t.Errorf("the phone rang %d times more", w.provider.asks-asks)
	}

	// More than was agreed to, a client that wants the phone, or an old sign-in.
	w.software("more", fields{"userClaims": []string{"name", "birthdate"}})
	if rec := j.open("git", url.Values{"prompt": {"consent"}}); rec.Code != 200 {
		t.Errorf("a client that wants the question got %d", rec.Code)
	}
	for _, change := range []url.Values{{"prompt": {"login"}}, {"max_age": {"0"}}, {"max_age": {"soon"}}} {
		page := j.open("git", change)
		if page.Code != 200 || j.page(page, "/authorize/status", fields{}).text("status") != "none" {
			t.Errorf("%v did not ask the phone", change)
		}
	}
	if rec := j.open("git", url.Values{"scope": {"openid esignature"}}); rec.Code != 200 {
		t.Errorf("a scope for the person's number was given without a question: %d", rec.Code)
	}

	// Another browser knows nobody, nor does this one after a working day.
	if e := answerOf(t, w.newJar().open("git", url.Values{"prompt": {"none"}})).Get("error"); e != "login_required" {
		t.Errorf("another browser: %s", e)
	}
	if _, err := w.i.DB().Exec(context.Background(), `UPDATE sessions SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	if e := answerOf(t, j.open("git", url.Values{"prompt": {"none"}})).Get("error"); e != "login_required" {
		t.Errorf("the next day: %s", e)
	}
	// The phone is asked, and what git gets is not.
	page = j.open("git", nil)
	j.page(page, "/authorize/start", fields{"individualId": person})
	if s := j.page(page, "/authorize/status", fields{}); s.text("status") != "done" || !strings.Contains(s.text("goto"), "code=") {
		t.Errorf("the next day the page says %v", s.v)
	}
}

func TestADisabledPersonIsNotRemembered(t *testing.T) {
	w := newWorld(t)
	w.software("git", nil)
	j := w.newJar()
	j.signIn("git")
	if _, err := w.i.DB().Exec(context.Background(), `UPDATE people SET disabled_at = now()`); err != nil {
		t.Fatal(err)
	}
	if e := answerOf(t, j.open("git", url.Values{"prompt": {"none"}})).Get("error"); e != "login_required" {
		t.Errorf("got %s", e)
	}
}

func TestSigningOutEndsWhatTheBrowserRemembers(t *testing.T) {
	w := newWorld(t)
	w.software("git", nil)
	j := w.newJar()
	j.signIn("git")
	hint := func() string {
		return w.redeem(200, "git", answerOf(t, j.open("git", nil)).Get("code"), nil, clientSecret).text("id_token")
	}
	in := func() bool { return answerOf(t, j.open("git", url.Values{"prompt": {"none"}})).Get("code") != "" }
	home := "https://git.example.mn/bye"
	mine := hint()

	// Anybody can send a browser here: without the person's token it asks.
	for _, q := range []url.Values{{}, {"client_id": {"git"}, "post_logout_redirect_uri": {home}}, {"id_token_hint": {mine + "x"}, "client_id": {"git"}}} {
		rec := j.send("GET", "/oidc/logout?"+q.Encode(), nil, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), texts["mn"]["leave"]) || !in() {
			t.Errorf("%v ended the sign-in: %d", q, rec.Code)
		}
		if policy := rec.Header().Get("Content-Security-Policy"); q.Has("post_logout_redirect_uri") && !strings.HasSuffix(policy, "form-action 'self' https://git.example.mn") {
			t.Errorf("the browser may not go back after the button: %s", policy)
		}
	}
	rec := j.send("POST", "/oidc/logout", url.Values{"client_id": {"git"}, "post_logout_redirect_uri": {home}, "leave": {"1"}}, nil)
	if rec.Code != 303 || rec.Header().Get("Location") != home || in() {
		t.Errorf("the button answered %d %s", rec.Code, rec.Body)
	}

	j.signIn("git")
	rec = j.send("GET", "/oidc/logout?"+url.Values{"id_token_hint": {hint()}, "post_logout_redirect_uri": {home}, "state": {"s"}}.Encode(), nil, nil)
	if rec.Code != 303 || rec.Header().Get("Location") != home+"?state=s" || in() {
		t.Errorf("with the token: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	// Nobody is sent to another site.
	rec = j.send("GET", "/oidc/logout?"+url.Values{"client_id": {"git"}, "post_logout_redirect_uri": {"https://evil.example.org/"}}.Encode(), nil, nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `href="https://evil`) {
		t.Errorf("sent to another site: %d %s", rec.Code, rec.Body)
	}

	// The page of the address itself has the button too.
	j.signIn("git")
	front := j.send("GET", "/", nil, nil)
	if !strings.Contains(front.Body.String(), texts["mn"]["leaveYes"]) || !strings.Contains(front.Header().Get("Content-Security-Policy"), "form-action 'self'") {
		t.Errorf("the front page has no way out: %s", front.Body)
	}
}

func TestAClientWithASecretProvesItself(t *testing.T) {
	w := newWorld(t)
	w.software("git", nil)
	w.software("git", nil) // the answer was lost, and it is asked again
	bad := w.profile(fields{"clientId": "b", "clientAuthMethods": []string{"client_secret_basic"}})
	w.govstack("invalid_client_auth", "POST", "/client-mgmt/oidc-client", bad) // a key and no secret
	delete(bad, "publicKey")
	bad["clientSecret"] = "short"
	w.govstack("invalid_client_auth", "POST", "/client-mgmt/oidc-client", bad)
	w.govstack("invalid_client_auth", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientId": "b", "clientSecret": clientSecret}))

	j := w.newJar()
	if e := answerOf(t, j.open("git", url.Values{"code_challenge": {""}, "code_challenge_method": {""}})).Get("error"); e != "invalid_request" {
		t.Errorf("without PKCE: %s", e)
	}
	j.signIn("git")
	code := func() string { return answerOf(t, j.open("git", nil)).Get("code") }
	first := code()
	w.redeem(401, "git", first, nil, "another-secret")
	w.redeem(401, "git", first, url.Values{"client_id": {"git"}, "client_secret": {"another-secret"}}, "")
	w.redeem(401, "git", first, url.Values{"client_id": {"another"}}, clientSecret)
	w.redeem(400, "git", first, url.Values{"client_id": {"git"}}, "")
	w.redeem(400, "git", first, url.Values{"client_id": {"git"}, "client_assertion_type": {assertionType}, "client_assertion": {w.assertion(w.private, fields{"iss": "git", "sub": "git"})}}, "")
	w.redeem(200, "git", first, nil, clientSecret)
	w.redeem(200, "git", code(), url.Values{"client_id": {"git"}, "client_secret": {clientSecret}}, "")

	// A client with a key does not come in with a secret.
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(nil))
	w.redeem(401, "service", "x", nil, clientSecret)

	var kept int
	if err := w.i.DB().QueryRow(context.Background(), `SELECT count(*) FROM clients WHERE clients::text LIKE '%' || $1 || '%'`, clientSecret).Scan(&kept); err != nil || kept != 0 {
		t.Errorf("the secret is kept as it is: %d %v", kept, err)
	}
}

func TestTheNumberIsForThePlatformAlone(t *testing.T) {
	w := newWorld(t)
	all := w.key
	_, w.key = w.Key(permClients, blocksdk.PermWebhooks)
	f := w.profile(fields{"clientId": "shop", "userClaims": []string{"name", claimNumber}})
	w.govstack("invalid_claim", "POST", "/client-mgmt/oidc-client", f)
	w.govstack("", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientId": "shop"}))
	f["status"] = "active"
	w.govstack("invalid_claim", "PUT", "/client-mgmt/oidc-client/shop", f)
	w.key = all

	w.software("nexus", fields{"userClaims": []string{"name", claimNumber}})
	j := w.newJar()
	ask := url.Values{"claims": {`{"userinfo":{"name":{"essential":true},"individual_id":{"essential":true}}}`}}
	page := j.open("nexus", ask)
	if !strings.Contains(page.Body.String(), texts["mn"][claimNumber]) {
		t.Error("the page does not say that the number is given")
	}
	j.page(page, "/authorize/start", fields{"individualId": person})
	j.page(page, "/authorize/status", fields{})
	to, _ := url.Parse(j.page(page, "/authorize/consent", fields{"accept": true, "claims": []string{"name", claimNumber}}).text("goto"))
	tokens := w.redeem(200, "nexus", to.Query().Get("code"), nil, clientSecret)
	if id := w.claimsOf(tokens.text("id_token")); id[claimNumber] != nil {
		t.Errorf("the number is in the id token, which goes in addresses: %v", id)
	}
	var info fields
	_ = json.Unmarshal(w.Do(200, "GET", "/oidc/userinfo", tokens.text("access_token"), "").Body.Bytes(), &info)
	if info[claimNumber] != person {
		t.Errorf("userinfo says %v", info)
	}
}

func TestTheGeregeIDIsGivenToWhomItIsRegisteredFor(t *testing.T) {
	w := newWorld(t)
	w.provider.who = &evidence{id: person, attributes: map[string]string{"name": "Сорил Иргэн", claimGerege: "42"}}
	w.i.provider = withGerege{w.provider}
	all := w.key
	_, w.key = w.Key(permClients, blocksdk.PermWebhooks)
	w.govstack("invalid_claim", "POST", "/client-mgmt/oidc-client", w.profile(fields{"clientId": "shop", "userClaims": []string{claimGerege}}))
	w.key = all
	w.software("mail", fields{"userClaims": []string{"name", claimGerege}})
	j := w.newJar()
	page := j.open("mail", url.Values{"claims": {`{"userinfo":{"gerege_id":{"essential":true}}}`}})
	if !strings.Contains(page.Body.String(), texts["mn"][claimGerege]) {
		t.Error("the page does not say that it is given")
	}
	j.page(page, "/authorize/start", fields{"individualId": person})
	j.page(page, "/authorize/status", fields{})
	to, _ := url.Parse(j.page(page, "/authorize/consent", fields{"accept": true, "claims": []string{claimGerege}}).text("goto"))
	tokens := w.redeem(200, "mail", to.Query().Get("code"), nil, clientSecret)
	if id := w.claimsOf(tokens.text("id_token")); id[claimGerege] != nil {
		t.Errorf("it is in the id token, which goes in addresses: %v", id)
	}
	var info fields
	_ = json.Unmarshal(w.Do(200, "GET", "/oidc/userinfo", tokens.text("access_token"), "").Body.Bytes(), &info)
	if info[claimGerege] != "42" {
		t.Errorf("userinfo says %v", info)
	}
}

type withGerege struct{ provider }

func (withGerege) claims() []string { return []string{"name", claimGerege} }

func TestWhatIsRememberedIsNotReadable(t *testing.T) {
	w := newWorld(t)
	w.software("git", nil)
	j := w.newJar()
	j.signIn("git")
	var life time.Duration
	var row string
	if err := w.i.DB().QueryRow(context.Background(), `SELECT expires_at - authenticated_at, sessions::text FROM sessions`).Scan(&life, &row); err != nil || life > sessionLife {
		t.Fatalf("%s %v", life, err)
	}
	c := j.cookies["__Host-identity-session"]
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || strings.Contains(row, c.Value) || strings.Contains(row, person) {
		t.Errorf("the cookie is %v, the row %s", c, row)
	}
}

// samePhone approves on the phone the page is open on, and then comes back.
type samePhone struct{ *scripted }

func (samePhone) app([]byte) string { return "https://app.example.mn/" }
func (samePhone) returned(state []byte, _, _ string) []byte {
	return append([]byte("back:"), state...)
}
func (samePhone) back(state []byte) bool { return strings.HasPrefix(string(state), "back:") }
func (p samePhone) result(ctx context.Context, state []byte) (outcome, *evidence, error) {
	if !p.back(state) {
		return waiting, nil, nil
	}
	return p.scripted.result(ctx, state[len("back:"):])
}

// The tab that the application opened finishes the sign-in: were it the one the
// person left, they would look at a page that says it is over.
func TestTheTabThatThePhoneOpensGoesOn(t *testing.T) {
	w := newWorld(t)
	w.i.provider = samePhone{w.provider}
	w.software("git", nil)
	j := w.newJar()
	for range 2 { // with the consent, and then without
		left := j.open("git", url.Values{"prompt": {"login"}})
		session := j.page(left, "/authorize/start", fields{"callbackUrl": "x"}).text("session_id")
		if s := j.page(left, "/authorize/status", fields{"session_id": session}).text("status"); session == "" || s != "waiting" {
			t.Fatalf("before the return: %q %q", session, s)
		}
		_, rest, _ := strings.Cut(left.Body.String(), `data-transaction="`)
		id, _, _ := strings.Cut(rest, `"`)
		if rec := j.send("POST", "/authorize/return", nil, fields{"transactionId": id, "session": "s", "proof": "p"}); rec.Code != 204 {
			t.Fatalf("the return answered %d %s", rec.Code, rec.Body)
		}
		if s := j.page(left, "/authorize/status", fields{"session_id": session}); s.text("state") != "RUNNING" {
			t.Errorf("the tab that was left goes on: %v", s)
		}
		opened := j.send("GET", "/authorize/continue?transaction="+id, nil, nil)
		if opened.Code != 200 || !strings.Contains(opened.Body.String(), `href="https://git.example.mn/"`) {
			t.Fatalf("the new tab: %d %s", opened.Code, opened.Body)
		}
		s := j.page(opened, "/authorize/status", fields{})
		if s.text("status") == "consent" {
			s = j.page(opened, "/authorize/consent", fields{"accept": true, "claims": []string{"name"}})
		}
		if !strings.HasPrefix(s.text("goto"), "https://git.example.mn/callback?") {
			t.Errorf("the new tab does not get back to the service: %v", s)
		}
	}
}
