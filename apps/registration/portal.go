package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
)

// The block's own portal, where people apply. They sign in with OpenID Connect,
// at the Identity block or another provider. The browser gets a cookie and none
// of the tokens.

const (
	sessionLife = 4 * time.Hour
	signinLife  = 15 * time.Minute
	// headerPortal is on every request of the portal's pages that changes
	// something. Another site cannot send it, so it cannot use the cookie.
	headerPortal = "X-Registration-Portal"
)

func secret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashed(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

// cookie is one that only this host gets.
func (g *registration) cookie(name, value string, life time.Duration) *http.Cookie {
	c := &http.Cookie{Name: g.cookieName(name), Value: value, Path: "/", MaxAge: int(life / time.Second), HttpOnly: true, Secure: g.overTLS(), SameSite: http.SameSiteLaxMode}
	if value == "" {
		c.MaxAge = -1
	}
	return c
}

func (g *registration) overTLS() bool { return strings.HasPrefix(g.address(), "https:") }

func (g *registration) cookieName(name string) string {
	if g.overTLS() {
		return "__Host-registration-" + name
	}
	return "registration-" + name
}

// clientKey is the key with which the block proves itself to the provider. It
// is made once.
func (g *registration) clientKey(ctx context.Context) (*jose.JSONWebKey, error) {
	const about = "client-key"
	var sealed []byte
	err := g.DB().QueryRow(ctx, `SELECT key FROM settings WHERE key IS NOT NULL`).Scan(&sealed)
	if none(err) {
		private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		key := jose.JSONWebKey{Key: private}
		print, err := key.Thumbprint(5) // crypto.SHA256
		if err != nil {
			return nil, err
		}
		key.KeyID = base64.RawURLEncoding.EncodeToString(print)
		if err := g.DB().QueryRow(ctx, `INSERT INTO settings (data, key) VALUES ($1, $2) ON CONFLICT (one) DO UPDATE SET key = coalesce(settings.key, $2) RETURNING key`,
			encode(usual), g.Seal(encode(key), about)).Scan(&sealed); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	key := &jose.JSONWebKey{}
	return key, g.Unseal(sealed, about, key)
}

// provider is what the sign-in provider says of itself.
type provider struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	UserInfo      string `json:"userinfo_endpoint"`
	Keys          string `json:"jwks_uri"`
	End           string `json:"end_session_endpoint"`

	set SignIn
}

func (g *registration) provider(ctx context.Context) (*provider, error) {
	set, err := g.settings(ctx, g.DB())
	if err != nil {
		return nil, err
	}
	if set.SignIn == nil || g.address() == "" {
		return nil, conflict("NO_SIGN_IN", "nobody has set up the sign-in yet")
	}
	p := &provider{set: *set.SignIn}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.set.Issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	body, _, err := g.ask(req)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, p); err != nil || p.Issuer != p.set.Issuer {
		return nil, badGateway("SIGN_IN", "the sign-in provider does not say that it is "+p.set.Issuer)
	}
	for _, u := range []string{p.Authorization, p.Token, p.UserInfo, p.Keys} {
		if !strings.HasPrefix(u, "https://") && !blocksdk.ForTests() {
			return nil, badGateway("SIGN_IN", "the sign-in provider has an address that is not https")
		}
	}
	return p, nil
}

func (g *registration) ask(req *http.Request) (body []byte, kind string, err error) {
	res, err := g.HTTP().Do(req)
	if err != nil {
		return nil, "", badGateway("SIGN_IN", "the sign-in provider does not answer")
	}
	defer func() { _ = res.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || res.StatusCode != http.StatusOK {
		return nil, "", badGateway("SIGN_IN", fmt.Sprintf("the sign-in provider answered %d", res.StatusCode))
	}
	kind, _, _ = mime.ParseMediaType(res.Header.Get("Content-Type"))
	return body, kind, nil
}

// signin is what is remembered while somebody is away signing in.
type signin struct {
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	To       string `json:"to"` // the service that they were about to apply for
}

func (g *registration) startSignIn(r request) (any, error) {
	p, err := g.provider(r.Context())
	if err != nil {
		return nil, err
	}
	state := secret()
	in := signin{Nonce: secret(), Verifier: secret()}
	if to := r.URL.Query().Get("service"); serviceKey.MatchString(to) {
		in.To = to
	}
	if _, err := g.DB().Exec(r.Context(), `INSERT INTO logins (state, secret, expires_at) VALUES ($1, $2, $3)`, hashed(state), g.Seal(encode(in), "signin"), time.Now().Add(signinLife)); err != nil {
		return nil, err
	}
	scope := p.set.Scope
	if scope == "" {
		scope = "openid profile"
	}
	wanted, err := g.wantedClaims(r.Context())
	if err != nil {
		return nil, err
	}
	at, err := url.Parse(p.Authorization)
	if err != nil {
		return nil, err
	}
	q := at.Query()
	for name, v := range map[string]string{"response_type": "code", "client_id": p.set.ClientID, "redirect_uri": g.address() + "/portal/callback", "scope": scope, "state": state, "nonce": in.Nonce,
		"code_challenge": base64.RawURLEncoding.EncodeToString(hashed(in.Verifier)), "code_challenge_method": "S256", "claims": string(encode(map[string]any{"userinfo": wanted})), "ui_locales": lang(r.Request)} {
		q.Set(name, v)
	}
	at.RawQuery = q.Encode()
	// The browser that comes back has to be the one that left.
	http.SetCookie(r.W, g.cookie("signin", state, signinLife))
	http.Redirect(r.W, r.Request, at.String(), http.StatusSeeOther)
	return blockapi.Sent{}, nil
}

// wantedClaims are those that the forms take from the sign-in, and what the
// portal itself says and writes to.
func (g *registration) wantedClaims(ctx context.Context) (map[string]any, error) {
	out := map[string]any{"name": nil, "email": nil, "phone_number": nil}
	rows, err := g.DB().Query(ctx, `SELECT DISTINCT claim #>> '{}' FROM services s JOIN LATERAL (SELECT model FROM versions WHERE service_id = s.id AND version > 0 ORDER BY version DESC LIMIT 1) v ON true
		CROSS JOIN LATERAL jsonb_path_query(v.model, 'strict $.screens.**.claim ? (@ != "")') claim WHERE s.enabled`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = nil
	}
	return out, rows.Err()
}

func (g *registration) finishSignIn(r request) (any, error) {
	q := r.URL.Query()
	back := func(to string) (any, error) {
		http.SetCookie(r.W, g.cookie("signin", "", 0))
		http.Redirect(r.W, r.Request, g.address()+"/portal"+to, http.StatusSeeOther)
		return blockapi.Sent{}, nil
	}
	c, err := r.Cookie(g.cookieName("signin"))
	if err != nil || q.Get("state") == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(q.Get("state"))) != 1 {
		return back("?signin=again")
	}
	var sealed []byte
	err = g.DB().QueryRow(r.Context(), `DELETE FROM logins WHERE state = $1 AND expires_at > now() RETURNING secret`, hashed(q.Get("state"))).Scan(&sealed)
	if none(err) {
		return back("?signin=again")
	}
	if err != nil {
		return nil, err
	}
	var in signin
	if err := g.Unseal(sealed, "signin", &in); err != nil {
		return nil, err
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		return back("?signin=refused")
	}
	p, err := g.provider(r.Context())
	if err != nil {
		return nil, err
	}
	if iss := q.Get("iss"); iss != "" && iss != p.Issuer {
		return back("?signin=again")
	}
	claims, err := g.redeem(r.Context(), p, q.Get("code"), in)
	var refused problem
	if errors.As(err, &refused) {
		_ = g.note(r.Context(), g.DB(), who{Actor: ownPortal}, nil, "", "sign-in failed", map[string]any{"why": refused.Message})
		return back("?signin=failed")
	}
	if err != nil {
		return nil, err
	}
	id := secret()
	if _, err := g.DB().Exec(r.Context(), `INSERT INTO sessions (id, claims, expires_at) VALUES ($1, $2, $3)`, hashed(id), g.Seal(encode(claims), "session"), time.Now().Add(sessionLife)); err != nil {
		return nil, err
	}
	http.SetCookie(r.W, g.cookie("session", id, sessionLife))
	if in.To != "" {
		return back("#/service/" + in.To)
	}
	return back("#/applications")
}

var signatures = []jose.SignatureAlgorithm{jose.RS256, jose.PS256, jose.ES256}

// redeem exchanges the code for who signed in.
func (g *registration) redeem(ctx context.Context, p *provider, code string, in signin) (map[string]any, error) {
	wrong := func(why string) (map[string]any, error) { return nil, badGateway("SIGN_IN", why) }
	key, err := g.clientKey(ctx)
	if err != nil {
		return nil, err
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: *key}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	assertion, err := jwt.Signed(signer).Claims(jwt.Claims{Issuer: p.set.ClientID, Subject: p.set.ClientID, Audience: jwt.Audience{p.Token}, ID: uuid.NewString(),
		IssuedAt: jwt.NewNumericDate(now), Expiry: jwt.NewNumericDate(now.Add(2 * time.Minute))}).Serialize()
	if err != nil {
		return nil, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {g.address() + "/portal/callback"}, "client_id": {p.set.ClientID}, "code_verifier": {in.Verifier},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}, "client_assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, _, err := g.ask(req)
	if err != nil {
		return nil, err
	}
	var tokens struct {
		ID     string `json:"id_token"`
		Access string `json:"access_token"`
	}
	if json.Unmarshal(body, &tokens) != nil || tokens.ID == "" || tokens.Access == "" {
		return wrong("the sign-in provider gave no tokens")
	}

	if req, err = http.NewRequestWithContext(ctx, http.MethodGet, p.Keys, nil); err != nil {
		return nil, err
	}
	if body, _, err = g.ask(req); err != nil {
		return nil, err
	}
	var keys jose.JSONWebKeySet
	if err := json.Unmarshal(body, &keys); err != nil {
		return wrong("the sign-in provider's keys cannot be read")
	}
	var standard jwt.Claims
	var own struct {
		Nonce string `json:"nonce"`
	}
	token, err := jwt.ParseSigned(tokens.ID, signatures)
	if err != nil || token.Claims(keys, &standard, &own) != nil {
		return wrong("the ID token is not signed by the provider")
	}
	if standard.Expiry == nil || standard.Subject == "" || own.Nonce != in.Nonce ||
		standard.Validate(jwt.Expected{Issuer: p.Issuer, AnyAudience: jwt.Audience{p.set.ClientID}}) != nil {
		return wrong("the ID token is not for this sign-in")
	}

	if req, err = http.NewRequestWithContext(ctx, http.MethodGet, p.UserInfo, nil); err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tokens.Access)
	body, kind, err := g.ask(req)
	if err != nil {
		return nil, err
	}
	claims := map[string]any{}
	if kind == "application/jwt" {
		text := strings.TrimSpace(string(body))
		if strings.Count(text, ".") == 4 {
			sealed, err := jose.ParseEncryptedCompact(text, []jose.KeyAlgorithm{jose.ECDH_ES, jose.ECDH_ES_A128KW, jose.ECDH_ES_A256KW}, []jose.ContentEncryption{jose.A128GCM, jose.A256GCM, jose.A128CBC_HS256, jose.A256CBC_HS512})
			if err != nil {
				return wrong("the person's data cannot be read")
			}
			plain, err := sealed.Decrypt(key.Key)
			if err != nil {
				return wrong("the person's data is encrypted for another key")
			}
			text = string(plain)
		}
		token, err := jwt.ParseSigned(text, signatures)
		if err != nil || token.Claims(keys, &claims) != nil {
			return wrong("the person's data is not signed by the provider")
		}
	} else if err := json.Unmarshal(body, &claims); err != nil {
		return wrong("the person's data cannot be read")
	}
	if claims["sub"] != standard.Subject {
		return wrong("the person's data is somebody else's")
	}
	for _, name := range []string{"iss", "aud", "iat", "exp", "nbf", "jti"} {
		delete(claims, name)
	}
	claims[ownToken] = tokens.ID
	return claims, nil
}

// ownToken is where a session keeps the ID token, which signing out shows to the
// provider. It is no claim: session takes it out.
const ownToken = " id_token"

// session is who is signed in, nil when nobody is.
func (g *registration) session(r *http.Request) (map[string]any, error) {
	claims, err := g.wholeSession(r)
	delete(claims, ownToken)
	return claims, err
}

func (g *registration) wholeSession(r *http.Request) (map[string]any, error) {
	c, err := r.Cookie(g.cookieName("session"))
	if err != nil {
		return nil, nil //nolint:nilerr // it only says that there is no cookie
	}
	var sealed []byte
	err = g.DB().QueryRow(r.Context(), `SELECT claims FROM sessions WHERE id = $1 AND expires_at > now()`, hashed(c.Value)).Scan(&sealed)
	if none(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	claims := map[string]any{}
	return claims, g.Unseal(sealed, "session", &claims)
}

// open is for the portal's pages before anybody has signed in.
func (g *registration) open(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		g.Answer(request{Request: r, W: w, By: who{Actor: ownPortal}}, h)
	}
}

// perMinute is how much one person can ask of the portal. Every answer that is
// changed is a request, and nobody fills in four a second.
const perMinute = 240

// paces counts what each person asked for in the minute that is going on. Each
// copy of the block counts for itself.
type paces struct {
	mu    sync.Mutex
	by    map[string]*pace
	swept time.Time
}

type pace struct {
	from time.Time
	n    int
}

func (p *paces) within(person string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	over := func(one *pace) bool { return now.Sub(one.from) >= time.Minute }
	if now.Sub(p.swept) >= time.Minute {
		maps.DeleteFunc(p.by, func(_ string, one *pace) bool { return over(one) })
		p.swept = now
	}
	one := p.by[person]
	if one == nil || over(one) {
		one = &pace{from: now}
		p.by[person] = one
	}
	one.n++
	return one.n <= perMinute
}

// own is for whoever is signed in at the portal.
func (g *registration) own(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Header.Get(headerPortal) == "" {
			blocksdk.Fail(w, http.StatusForbidden, "FORBIDDEN", headerPortal+" is missing")
			return
		}
		claims, err := g.session(r)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		sub, _ := claims["sub"].(string)
		if sub == "" {
			blocksdk.Fail(w, http.StatusUnauthorized, "SIGN_IN", "nobody is signed in")
			return
		}
		if !g.paces.within(sub, time.Now()) {
			blocksdk.TooMany(w)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), claimsKey{}, claims))
		g.Answer(request{Request: r, W: w, By: who{Actor: ownPortal, Person: sub}}, h)
	}
}

func (g *registration) portalMe(r request) (any, error) {
	claims, err := g.session(r.Request)
	if err != nil {
		return nil, err
	}
	set, err := g.settings(r.Context(), g.DB())
	if err != nil {
		return nil, err
	}
	out := map[string]any{"signedIn": claims != nil, "signIn": set.SignIn != nil && g.address() != "", "pays": set.Payment != nil}
	if claims != nil {
		out["name"] = claims["name"]
	}
	return out, nil
}

// signOut ends the session here. The provider remembers the person too, so the
// answer is where the browser goes to end that: it comes back to the portal.
func (g *registration) signOut(r request) (any, error) {
	was, err := g.wholeSession(r.Request)
	if err != nil {
		return nil, err
	}
	if c, err := r.Cookie(g.cookieName("session")); err == nil {
		if _, err := g.DB().Exec(r.Context(), `DELETE FROM sessions WHERE id = $1`, hashed(c.Value)); err != nil {
			return nil, err
		}
	}
	http.SetCookie(r.W, g.cookie("session", "", 0))
	p, err := g.provider(r.Context())
	if err != nil {
		slog.WarnContext(r.Context(), "signed out here only: the sign-in provider does not answer", "error", err)
		return gone(), nil
	}
	at, err := url.Parse(p.End)
	if err != nil || at.Host == "" || at.Scheme != "https" && !blocksdk.ForTests() {
		return gone(), nil //nolint:nilerr // the provider has no address for it
	}
	q := at.Query()
	q.Set("client_id", p.set.ClientID)
	q.Set("post_logout_redirect_uri", g.address()+"/portal")
	q.Set("ui_locales", lang(r.Request))
	if token, _ := was[ownToken].(string); token != "" {
		q.Set("id_token_hint", token)
	}
	at.RawQuery = q.Encode()
	return map[string]any{"goto": at.String()}, nil
}

// envName is what this installation calls its portal.
const envName = "REGISTRATION_NAME"

// portalPage serves one page of the portal, which is told what the portal is called.
func portalPage(files fs.FS, name string) http.HandlerFunc {
	page, err := fs.ReadFile(files, name)
	if err != nil {
		panic(err)
	}
	if called := strings.TrimSpace(os.Getenv(envName)); called != "" {
		page = bytes.Replace(page, []byte("<html "), []byte(`<html data-name="`+html.EscapeString(called)+`" `), 1)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(page))
	}
}
