package main

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

const (
	transactionLife = 15 * time.Minute
	codeLife        = time.Minute
	attemptsOnPage  = 10
)

// transaction is one visit to /authorize.
type transaction struct {
	hash                 []byte
	client               *client
	redirect             string
	state, nonce         string
	scopes               []string
	essential, voluntary []string
	browser              []byte
	askConsent           bool
	level                string // that the person has to prove at least
	byLevel              bool   // the client is told the level
}

func (t *transaction) claims() []string { return slices.Concat(t.essential, t.voluntary) }

// transactionBy gives nil for one that is not there, over or run out.
func (i *identity) transactionBy(ctx context.Context, hash []byte) (*transaction, error) {
	t := transaction{hash: hash}
	var id string
	err := i.DB().QueryRow(ctx, `SELECT client_id, redirect_uri, state, nonce, scopes, essential, voluntary, browser_hash, ask_consent, level, by_level
		FROM transactions WHERE hash = $1 AND completed_at IS NULL AND expires_at > now()`, hash).
		Scan(&id, &t.redirect, &t.state, &t.nonce, &t.scopes, &t.essential, &t.voluntary, &t.browser, &t.askConsent, &t.level, &t.byLevel)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.client, err = i.clientByID(ctx, id); err != nil || t.client == nil {
		return nil, err
	}
	return &t, nil
}

// back is where the browser goes with an answer for the client.
func back(redirect string, answer url.Values) string {
	u, _ := url.Parse(redirect) // it was checked when the client was registered
	q := u.Query()
	for name, values := range answer {
		if values[0] != "" {
			q.Set(name, values[0])
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (i *identity) denied(t *transaction) string {
	return back(t.redirect, url.Values{"error": {"access_denied"}, "error_description": {"the person did not agree"}, "state": {t.state}, "iss": {i.issuer}})
}

// wanted is what a client asks for with the claims parameter: OpenID Connect's
// {"userinfo": {"name": {"essential": true}}}, GovStack's example of the same
// without "userinfo", or just names.
func wanted(raw string) (essential, voluntary []string) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil {
		return nil, strings.Fields(raw)
	}
	if inner, ok := fields["userinfo"]; ok {
		fields = nil
		_ = json.Unmarshal(inner, &fields) // nothing is asked for when it is not an object
	}
	for name, how := range fields {
		var o struct {
			Essential bool `json:"essential"`
		}
		_ = json.Unmarshal(how, &o) // null is a claim asked for, not essential
		if o.Essential {
			essential = append(essential, name)
		} else {
			voluntary = append(voluntary, name)
		}
	}
	return essential, voluntary
}

func known(asked []string, lists ...[]string) []string {
	out := []string{}
	for _, a := range asked {
		if !slices.Contains(out, a) && !slices.ContainsFunc(lists, func(l []string) bool { return !slices.Contains(l, a) }) {
			out = append(out, a)
		}
	}
	slices.Sort(out)
	return out
}

// authorize is OpenID Connect's authorization endpoint: the page on which a
// person signs in and decides what the client gets.
func (i *identity) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c, err := i.clientByID(r.Context(), q.Get("client_id"))
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	redirect := q.Get("redirect_uri")
	// Until the address is known to be the client's, nobody is sent to it.
	if c == nil || !slices.Contains(c.redirects, redirect) {
		i.render(w, r, http.StatusBadRequest, view{Wrong: true})
		return
	}
	fail := func(code, why string) {
		http.Redirect(w, r, back(redirect, url.Values{"error": {code}, "error_description": {why}, "state": {q.Get("state")}, "iss": {i.issuer}}), http.StatusSeeOther)
	}
	asked := known(strings.Fields(q.Get("scope")), scopes())
	challenge := q.Get("code_challenge")
	switch {
	case q.Get("response_type") != "code":
		fail("unsupported_response_type", "response_type has to be code")
		return
	case len(asked) == 0:
		fail("invalid_scope", "scope has to have openid")
		return
	case len(q.Get("state")) > 1024 || len(q.Get("nonce")) > 1024:
		fail("invalid_request", "state or nonce is too long")
		return
	case q.Get("code_challenge_method") != "" && q.Get("code_challenge_method") != "S256", challenge != "" && (len(challenge) != 43 || q.Get("code_challenge_method") == ""):
		fail("invalid_request", "code_challenge_method has to be S256")
		return
	case !slices.Contains(c.acrs, i.provider.acr()) && weakest(c.acrs) == "":
		fail("invalid_request", "the client is not registered for "+i.provider.acr()+", which is how people sign in here")
		return
	case c.secret != nil && challenge == "":
		fail("invalid_request", "a client with a secret has to send a code_challenge")
		return
	}
	prompt := strings.Fields(q.Get("prompt"))
	quiet := slices.Contains(prompt, "none")
	s, err := i.sessionOf(r)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	level, byLevel := c.level(q.Get("acr_values"))
	if s != nil && (!enough(s.level, level) || slices.Contains(prompt, "login") || slices.Contains(prompt, "select_account") || !s.recent(q.Get("max_age"))) {
		s = nil
	}
	if s != nil {
		// Somebody who has closed their access has to open it first.
		shut, err := i.closed(r.Context(), i.DB(), s.person)
		switch {
		case err != nil:
			blocksdk.Broken(w, r, err)
			return
		case shut && quiet:
			fail("access_denied", "the person has closed their access")
			return
		case shut:
			http.Redirect(w, r, "/me", http.StatusSeeOther)
			return
		}
	}
	if s == nil && quiet {
		fail("login_required", "nobody is signed in in this browser")
		return
	}
	essential, voluntary := wanted(q.Get("claims"))
	for _, s := range asked {
		voluntary = append(voluntary, scopeClaims[s]...)
	}
	essential = known(essential, c.claims, i.claims())
	voluntary = slices.DeleteFunc(known(voluntary, c.claims, i.claims()), func(s string) bool { return slices.Contains(essential, s) })
	locales := strings.Fields(q.Get("claims_locales"))
	if len(locales) > 5 {
		locales = locales[:5]
	}

	t := &transaction{client: c, redirect: redirect, state: q.Get("state"), nonce: q.Get("nonce"), scopes: asked,
		essential: essential, voluntary: voluntary, askConsent: slices.Contains(prompt, "consent"), level: level, byLevel: byLevel}
	var agreed []string
	var before bool
	if s != nil {
		if agreed, before, err = i.agreed(r.Context(), t, s.person); err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		if quiet && !before {
			fail("consent_required", "the person has not agreed to this yet")
			return
		}
	}
	id, err := i.openTransaction(w, r, t, locales, challenge)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if s != nil {
		a, err := i.adopt(r.Context(), t, s)
		var to string
		if err == nil && before {
			to, err = i.finish(r.Context(), t, a, agreed)
		}
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		if before {
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
	}
	i.signInPage(w, r, t, id, s != nil)
}

// openTransaction keeps a visit, and ties it to this browser. It gives the
// page's id for it, which is a secret.
func (i *identity) openTransaction(w http.ResponseWriter, r *http.Request, t *transaction, locales []string, challenge string) (string, error) {
	id, browser := secret(), secret()
	t.hash = hashed(id)
	if _, err := i.DB().Exec(r.Context(), `INSERT INTO transactions (hash, browser_hash, client_id, redirect_uri, state, nonce, scopes, essential, voluntary, locales, code_challenge, expires_at, ask_consent, level, by_level)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`, t.hash, hashed(browser), t.client.id, t.redirect, t.state, t.nonce,
		t.scopes, t.essential, t.voluntary, append([]string{}, locales...), challenge, time.Now().Add(transactionLife), t.askConsent, t.level, t.byLevel); err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{Name: cookieOf(t.hash), Value: browser, Path: "/authorize", MaxAge: int(transactionLife / time.Second),
		HttpOnly: true, Secure: i.secure(), SameSite: http.SameSiteStrictMode})
	return id, nil
}

// claims are what clients can get: what the provider says, and its number.
func (i *identity) claims() []string { return append(slices.Clone(i.provider.claims()), claimNumber) }

// finish ends a sign-in with what the person gives.
func (i *identity) finish(ctx context.Context, t *transaction, a *attempt, claims []string) (to string, err error) {
	if err = i.accept(ctx, a, claims, t.scopes); err == nil {
		to, _, err = i.complete(ctx, t, a)
	}
	return to, err
}

// cookieOf is a cookie for each transaction, so that two tabs do not mix.
func cookieOf(hash []byte) string { return "identity-" + hex.EncodeToString(hash[:8]) }

type view struct {
	Wrong, Front, Local       bool
	Returning, Over           bool       // from the application on the same phone
	Leaving, Left, Known      bool       // the pages for signing out, and somebody who is signed in
	Query                     url.Values // of the request to sign out, to be sent again
	Back, Other               string
	Site                      string // of the service, to go back to
	Stay                      string // services that signing out here does not sign out of
	Mine                      *mine  // the person's own page
	Transaction, Client, Host string
	Essential, Voluntary      []string
	Wallet, Signs, Registers  bool
	Passkey, Code             bool // ways that will do for this service
	Lang, Switch, Here        string
	T                         map[string]string
}

var pageTemplate = template.Must(template.ParseFS(page, "page/authorize.html", "page/mine.html"))

func (i *identity) render(w http.ResponseWriter, r *http.Request, status int, v view) {
	v.Lang = languageOf(r)
	v.T = texts[v.Lang]
	// The same address in the other language, which begins a new sign-in.
	q := r.URL.Query()
	q.Set("ui_locales", v.T["otherLang"])
	v.Switch = "?" + q.Encode()
	q.Set("ui_locales", v.Lang)
	q.Set("prompt", "login")
	v.Other = "?" + q.Encode()     // to sign in as somebody else
	here, _ := url.Parse(i.issuer) // checked when the block started
	v.Here = here.Host
	v.Local = local(here.Hostname()) && os.Getenv("IDENTITY_PROVIDER") == "test"
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	action := "'none'"
	if v.Leaving || v.Known && (v.Front || v.Mine != nil) {
		action = "'self'"
		// Browsers hold the redirect after a form to this too.
		if to, err := url.Parse(v.Back); err == nil && to.Host != "" {
			action += " " + to.Scheme + "://" + to.Host
		}
	}
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action "+action)
	w.WriteHeader(status)
	_ = pageTemplate.Execute(w, v) // the browser went away
}

// languageOf is the page's, by OpenID Connect's parameter for it.
func languageOf(r *http.Request) string {
	for _, tag := range strings.Fields(r.URL.Query().Get("ui_locales")) {
		if language, _, _ := strings.Cut(strings.ToLower(tag), "-"); texts[language] != nil {
			return language
		}
	}
	return "mn"
}

// local reports whether a block is at its developer's own computer.
func local(host string) bool {
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host).IsLoopback()
}

// front is for somebody who typed the block's address: there is no service to
// sign in to, and the page says how to get to one. The platform frames the
// block's administration at the same address, so this page is only for a
// browser that says it is in a window of its own.
func (i *identity) front(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Vary", "Sec-Fetch-Dest")
	if i.HasAdmins() && r.Header.Get("Sec-Fetch-Dest") != "document" {
		http.FileServerFS(options().Web).ServeHTTP(w, r)
		return
	}
	s, err := i.sessionOf(r)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	stay, err := i.staying(r.Context(), s)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	i.render(w, r, http.StatusOK, view{Front: true, Known: s != nil, Stay: stay})
}

// onPage is the transaction a page asks about. The type of the body keeps other
// sites out, which cannot send it without asking; the cookie is that of the browser where the page
// was opened, so that one who has only the id gets nowhere.
func (i *identity) onPage(w http.ResponseWriter, r *http.Request, id string) *transaction {
	t, err := i.transactionBy(r.Context(), hashed(id))
	if err != nil {
		blocksdk.Broken(w, r, err)
		return nil
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if t != nil && kind == "application/json" && t.openIn(r) {
		return t
	}
	blocksdk.Fail(w, http.StatusNotFound, "OVER", words(r)["jsOver"])
	return nil
}

// openIn reports whether the page was opened in the browser that asks.
func (t *transaction) openIn(r *http.Request) bool {
	c, err := r.Cookie(cookieOf(t.hash))
	return err == nil && t.browser != nil && subtle.ConstantTimeCompare(hashed(c.Value), t.browser) == 1
}

// words are the page's, for what e-ID's dialog shows as it is.
func words(r *http.Request) map[string]string {
	if strings.HasPrefix(r.Header.Get("Accept-Language"), "en") {
		return texts["en"]
	}
	return texts["mn"]
}

type pageStatus struct {
	Status string `json:"status"` // none, waiting, consent, refused, expired, done
	Code   string `json:"code,omitempty"`
	QR     string `json:"qr,omitempty"`
	Goto   string `json:"goto,omitempty"`
	// The same for e-ID Mongolia's dialog (page/eid-login.js), by its names.
	State      string     `json:"state,omitempty"` // RUNNING, COMPLETE, EXPIRED, REFUSED
	Session    string     `json:"session_id,omitempty"`
	Verify     string     `json:"verification_code,omitempty"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Link       string     `json:"device_link_url,omitempty"` // to scan
	QRRefresh  bool       `json:"qr_refresh,omitempty"`      // it changes every second
	DeviceLink string     `json:"device_link,omitempty"`     // to open on the same phone
}

var dialogStates = map[string]string{"waiting": "RUNNING", "consent": "COMPLETE", "done": "COMPLETE", "expired": "EXPIRED", "refused": "REFUSED"}

// returnPath is where the e-ID application comes back to; eidmongolia.mn takes no other path.
const returnPath = "/auth/eid/callback"

func (i *identity) startOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
		IndividualID  string `json:"individualId"`
		Wallet        bool   `json:"wallet"`
		// What e-ID's dialog sends: the number, and an address when it is on a phone.
		NationalID  string `json:"national_id"`
		CallbackURL string `json:"callbackUrl"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := i.onPage(w, r, body.TransactionID)
	if t == nil {
		return
	}
	if body.Wallet && i.walletLink != "" {
		err := i.mayTry(r.Context(), i.DB(), t.hash)
		var code string
		if err == nil {
			code, _, err = i.newLinkCode(r.Context(), t.hash)
		}
		if err != nil {
			i.notStarted(w, r, err)
			return
		}
		i.answerPage(w, r, pageStatus{Status: "waiting"}, i.walletLink+code)
		return
	}
	q := request{transaction: t.hash, individual: cmp.Or(body.IndividualID, body.NationalID), text: t.client.name}
	if body.CallbackURL != "" {
		q.callback = i.issuer + returnPath // whatever the page said
	}
	id, err := i.ask(r.Context(), q)
	if err != nil {
		i.notStarted(w, r, err)
		return
	}
	a, err := i.attemptBy(r.Context(), `id = $1`, id)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	i.showAttempt(w, r, a)
}

func (i *identity) notStarted(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errAskedTooOften) || errors.Is(err, errTooManyTries) {
		blocksdk.Fail(w, http.StatusTooManyRequests, "TOO_MANY", words(r)["jsMany"])
		return
	}
	blocksdk.Broken(w, r, err)
}

func (i *identity) answerPage(w http.ResponseWriter, r *http.Request, s pageStatus, link string) {
	if link != "" {
		var err error
		if s.QR, err = pictureOf(link); err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
	}
	i.answerStatus(w, s)
}

func (i *identity) answerStatus(w http.ResponseWriter, s pageStatus) {
	s.State = dialogStates[s.Status]
	blocksdk.Answer(w, http.StatusOK, s)
}

// qrOnPage is what the QR code says this second. It asks the provider nothing.
func (i *identity) qrOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
		Session       string `json:"session_id"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := i.onPage(w, r, body.TransactionID)
	if t == nil {
		return
	}
	a, err := i.attemptBy(r.Context(), `transaction_hash = $1`, t.hash)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	s := pageStatus{Status: "none"}
	if a != nil && a.status == "waiting" && a.state != nil {
		state, err := i.Open(a.state, "state:"+a.id)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		s.Status = "waiting"
		s.Link, _ = i.provider.link(state) // a request to a phone has none
	}
	i.answerStatus(w, s)
}

// returnPage is what the e-ID application opens on the phone when the person has
// approved there. Its script finds the sign-in that this browser began, gives
// the proof to it, and goes on to continuePage.
func (i *identity) returnPage(w http.ResponseWriter, r *http.Request) {
	i.render(w, r, http.StatusOK, view{Returning: true})
}

func (i *identity) returnOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
		Session       string `json:"session"`
		Proof         string `json:"proof"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := i.onPage(w, r, body.TransactionID)
	if t == nil {
		return
	}
	a, err := i.attemptBy(r.Context(), `transaction_hash = $1 AND status = 'waiting' AND provider_state IS NOT NULL`, t.hash)
	var state []byte
	if err == nil && a != nil {
		state, err = i.Open(a.state, "state:"+a.id)
	}
	if err == nil && state != nil {
		if state = i.provider.returned(state, body.Session, body.Proof); state != nil {
			_, err = i.DB().Exec(r.Context(), `UPDATE attempts SET provider_state = $2 WHERE id = $1 AND status = 'waiting'`, a.id, i.Seal(state, "state:"+a.id))
		}
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// continuePage is the page of a sign-in that has begun, opened again.
func (i *identity) continuePage(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("transaction")
	t, err := i.transactionBy(r.Context(), hashed(id))
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if t == nil || !t.openIn(r) {
		i.render(w, r, http.StatusNotFound, view{Over: true})
		return
	}
	i.signInPage(w, r, t, id, false)
}

func (i *identity) signInPage(w http.ResponseWriter, r *http.Request, t *transaction, id string, known bool) {
	host, _ := url.Parse(t.redirect) // checked when the client was registered
	i.render(w, r, http.StatusOK, view{Known: known, Transaction: id, Client: t.client.name, Host: host.Host, Site: host.Scheme + "://" + host.Host + "/", Essential: t.essential, Voluntary: t.voluntary,
		Passkey: enough(levelSubstantial, t.level), Code: enough(levelLow, t.level), Wallet: i.walletLink != "", Signs: slices.Contains(t.scopes, scopeSign), Registers: slices.Contains(t.scopes, scopeRegisters)})
}

// continuedElsewhere reports whether the application has come back to a tab of its own.
func (i *identity) continuedElsewhere(ctx context.Context, t *transaction) (bool, error) {
	a, err := i.attemptBy(ctx, `transaction_hash = $1 AND provider_state IS NOT NULL`, t.hash)
	if err != nil || a == nil || a.state == nil {
		return false, err
	}
	state, err := i.Open(a.state, "state:"+a.id)
	return err == nil && i.provider.back(state), err
}

func (i *identity) statusOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
		Session       string `json:"session_id"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := i.onPage(w, r, body.TransactionID)
	if t == nil {
		return
	}
	// The e-ID application comes back in a new tab. That is the one the person
	// looks at, so the dialog in the tab they left does not finish the sign-in.
	if body.Session != "" {
		left, err := i.continuedElsewhere(r.Context(), t)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		if left {
			i.answerStatus(w, pageStatus{Status: "waiting"})
			return
		}
	}
	// A wallet that has got as far as consent has finished the whole of it.
	done, err := i.attemptBy(r.Context(), `transaction_hash = $1 AND accepted_claims IS NOT NULL`, t.hash)
	if err == nil && done != nil {
		var to string
		if to, _, err = i.complete(r.Context(), t, done); err == nil {
			i.answerStatus(w, pageStatus{Status: "done", Goto: to})
			return
		}
	}
	var a *attempt
	if err == nil {
		// Without a wallet's failed tries, which are counted next to its attempt.
		a, err = i.attemptBy(r.Context(), `transaction_hash = $1 AND NOT (status = 'refused' AND failures > 0 AND linked_hash IS NULL)`, t.hash)
	}
	if err == nil && a != nil {
		a, err = i.follow(r.Context(), a)
	}
	// Somebody who has closed their access gets to their own page, and no further.
	if err == nil && a != nil && a.status == "approved" && !t.client.mine() {
		var shut bool
		if shut, err = i.closed(r.Context(), i.DB(), a.person); err == nil && shut {
			if err = i.begin(w, r, a); err == nil {
				err = i.decline(r.Context(), t)
			}
			if err == nil {
				i.answerStatus(w, pageStatus{Status: "done", Goto: i.myPage()})
				return
			}
		}
	}
	// Somebody who agreed to the same before is not asked again.
	if err == nil && a != nil && a.status == "approved" {
		var wallet, agreed bool
		var claims []string
		if err = i.DB().QueryRow(r.Context(), `SELECT linked_hash IS NOT NULL FROM attempts WHERE id = $1`, a.id).Scan(&wallet); err == nil && !wallet {
			claims, agreed, err = i.agreed(r.Context(), t, a.person)
		}
		if err == nil && agreed {
			var to string
			if err = i.begin(w, r, a); err == nil {
				to, err = i.finish(r.Context(), t, a, claims)
			}
			if err == nil {
				i.answerStatus(w, pageStatus{Status: "done", Goto: to})
				return
			}
		}
	}
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
	case a == nil:
		i.answerStatus(w, pageStatus{Status: "none"})
	default:
		i.showAttempt(w, r, a)
	}
}

func (i *identity) showAttempt(w http.ResponseWriter, r *http.Request, a *attempt) {
	s := pageStatus{Status: a.status, Code: a.code, Session: a.id, Verify: a.code, ExpiresAt: &a.expires}
	switch a.status {
	case "approved":
		s = pageStatus{Status: "consent"}
		// In a wallet that has not asked yet, the consent is the wallet's to ask.
		var wallet bool
		if err := i.DB().QueryRow(r.Context(), `SELECT linked_hash IS NOT NULL FROM attempts WHERE id = $1`, a.id).Scan(&wallet); err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		if wallet {
			s.Status = "waiting"
		}
	case "unlinked", "linked":
		s.Status = "waiting"
	case "waiting":
		if a.state == nil {
			break
		}
		state, err := i.Open(a.state, "state:"+a.id)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		s.Link, _ = i.provider.link(state) // a request to a phone has none
		s.DeviceLink, s.QRRefresh = i.provider.app(state), s.Link != ""
	}
	i.answerStatus(w, s)
}

// consentOnPage ends the sign-in with what the person chose.
func (i *identity) consentOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string   `json:"transactionId"`
		Accept        bool     `json:"accept"`
		Claims        []string `json:"claims"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := i.onPage(w, r, body.TransactionID)
	if t == nil {
		return
	}
	if !body.Accept {
		if err := i.decline(r.Context(), t); err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		i.answerStatus(w, pageStatus{Status: "done", Goto: i.denied(t)})
		return
	}
	a, err := i.attemptBy(r.Context(), `transaction_hash = $1 AND linked_hash IS NULL AND code_hash IS NULL AND status = 'approved'`, t.hash)
	if err == nil && a == nil {
		blocksdk.Fail(w, http.StatusConflict, "NOT_SIGNED_IN", "nobody has signed in on this page")
		return
	}
	if err == nil && !subset(body.Claims, t.claims()) {
		blocksdk.Fail(w, http.StatusBadRequest, "INVALID_CLAIMS", mistakes["invalid_accepted_claim"])
		return
	}
	var to string
	if err == nil {
		err = i.begin(w, r, a)
	}
	if err == nil {
		err = i.agree(r.Context(), t, a.person, body.Claims)
	}
	if err == nil {
		to, err = i.finish(r.Context(), t, a, body.Claims)
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	i.answerStatus(w, pageStatus{Status: "done", Goto: to})
}

func (i *identity) accept(ctx context.Context, a *attempt, claims, scopes []string) error {
	_, err := i.DB().Exec(ctx, `UPDATE attempts SET accepted_claims = $2, accepted_scopes = $3 WHERE id = $1 AND status = 'approved'`,
		a.id, append([]string{}, claims...), append([]string{}, scopes...))
	return err
}

// decline ends a transaction with nothing for the client. Its attempts stay a
// while without what they had of the person: they say how often a phone rang.
func (i *identity) decline(ctx context.Context, t *transaction) error {
	return pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE transactions SET completed_at = now() WHERE hash = $1 AND completed_at IS NULL`, t.hash); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE attempts SET status = CASE WHEN status = 'approved' THEN status ELSE 'refused' END, attributes = NULL, provider_state = NULL
			WHERE transaction_hash = $1`, t.hash)
		return err
	})
}

// errOver is a transaction that somebody else has just ended.
var errOver = errors.New("the transaction is over")

// complete ends a transaction: it makes the authorization code, with the part
// of the person's attributes that they agreed to, and keeps nothing else.
func (i *identity) complete(ctx context.Context, t *transaction, a *attempt) (to, code string, err error) {
	code = secret()
	err = pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		var locales []string
		var challenge string
		err := tx.QueryRow(ctx, `UPDATE transactions SET completed_at = now() WHERE hash = $1 AND completed_at IS NULL RETURNING locales, code_challenge`, t.hash).
			Scan(&locales, &challenge)
		if errors.Is(err, pgx.ErrNoRows) {
			return errOver
		}
		if err != nil {
			return err
		}
		if t.client.mine() {
			to = i.myPage() // the page is the block's own: it knows the session
			_, err := tx.Exec(ctx, `UPDATE attempts SET attributes = NULL, provider_state = NULL WHERE transaction_hash = $1`, t.hash)
			return err
		}
		if shut, err := i.closed(ctx, tx, a.person); err != nil {
			return err
		} else if shut {
			to = i.denied(t)
			return nil
		}
		var sealed []byte
		var claims, scopes, amr []string
		var level string
		var session *string // none in a wallet, or when it has just ended
		if err := tx.QueryRow(ctx, `SELECT a.attributes, a.accepted_claims, a.accepted_scopes, a.level, a.amr, s.id::text FROM attempts a LEFT JOIN sessions s ON s.id = a.session_id WHERE a.id = $1`,
			a.id).Scan(&sealed, &claims, &scopes, &level, &amr, &session); err != nil {
			return err
		}
		var all map[string]string
		if err := i.openJSON(sealed, "attributes:"+a.id, &all); err != nil {
			return err
		}
		kept := chosen(all, claims, locales)
		if slices.Contains(claims, claimNumber) {
			var national []byte
			err := tx.QueryRow(ctx, `SELECT national_sealed FROM people WHERE id = $1`, a.person).Scan(&national)
			if err == nil {
				national, err = i.Open(national, "person:"+a.person)
			}
			if err != nil {
				return err
			}
			kept[claimNumber] = string(national)
		}
		acr := i.provider.acr()
		if t.byLevel {
			acr = level
		}
		hash := hashed(code)
		attributes, err := i.sealJSON(kept, "grant:"+hex.EncodeToString(hash))
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO grants (code_hash, client_id, person_id, redirect_uri, nonce, code_challenge, scopes, attributes, authenticated_at, expires_at, acr, amr, session_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`, hash, t.client.id, a.person, t.redirect, t.nonce, challenge, scopes, attributes, a.at, time.Now().Add(codeLife), acr, amr, session); err != nil {
			return err
		}
		if session != nil {
			if _, err := tx.Exec(ctx, `INSERT INTO session_clients (session_id, client_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, *session, t.client.id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE attempts SET attributes = NULL, provider_state = NULL WHERE transaction_hash = $1`, t.hash); err != nil {
			return err
		}
		slices.Sort(claims)
		return i.note(ctx, tx, a.person, "oidc-client:"+t.client.id, "identity.consented",
			map[string]any{"client": t.client.name, "relyingParty": t.client.party, "claims": claims, "scopes": scopes})
	})
	if to == "" {
		to = back(t.redirect, url.Values{"code": {code}, "state": {t.state}, "iss": {i.issuer}})
	}
	return to, code, err
}
