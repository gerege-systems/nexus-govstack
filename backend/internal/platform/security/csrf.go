package security

import (
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// CSRFMiddleware rejects cross-site state-changing requests authenticated by
// the session cookie.
//
// Only the cookie is at risk. A cookie is ambient authority — the browser
// attaches it to a request the page did not intend to make — and that is the
// whole of what this defends. A client holding a bearer token has to put it on
// the request itself, so it is never sent by accident and never reaches here.
// That is the supported path for the desktop clients: they authenticate with
// Authorization: Bearer and are unaffected by everything below.
//
// The rule is that a cookie-authenticated write must carry positive evidence
// that a page of ours made it. The previous version asked the opposite — it
// refused what looked cross-site and allowed everything else — so a request
// with neither Origin nor Sec-Fetch-Site went through, and so did Sec-Fetch-Site:
// same-site, which on this deployment means a different product under
// gerege.mn rather than a different page of this one.

// WorkspaceSessionCookie is the session cookie's name outside production.
// It lives here because this is the file that decides which cookies need
// defending: adding a second cookie-authenticated surface is a change here.
const WorkspaceSessionCookie = "session_token"

// HostSessionCookie is its name in production. The __Host- prefix makes the
// browser refuse the cookie unless it is Secure, has Path=/ and no Domain, so
// a page on a sibling subdomain cannot plant a session of its own here (a
// login CSRF) or read one scoped wider than this host.
const HostSessionCookie = "__Host-session_token"

// SessionCookie is the one name the session cookie has in this environment;
// production reads only the prefixed one, or the prefix would protect nothing.
func SessionCookie() string {
	if config.IsProduction() {
		return HostSessionCookie
	}
	return WorkspaceSessionCookie
}

// hasAmbientCredential reports whether the browser would have attached a
// credential to this request on its own: the session cookie.
func hasAmbientCredential(r *http.Request) bool {
	_, err := r.Cookie(SessionCookie())
	return err == nil
}

// allowedOrigins is SafeCORSOrigins as scheme://host keys.
func allowedOrigins() map[string]struct{} {
	allowed := make(map[string]struct{})
	for _, raw := range SafeCORSOrigins() {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			allowed[u.Scheme+"://"+u.Host] = struct{}{}
		}
	}
	return allowed
}

func CSRFMiddleware(next http.Handler) http.Handler {
	// The standard library's check, on the same allowlist CORS answers with:
	// Sec-Fetch-Site same-origin or none settles it, and anything else —
	// same-site, cross-site, or an older browser's bare Origin — is decided by
	// that list (or by Origin naming the Host it was sent to). Deferring to the
	// list rather than judging the header keeps one policy instead of two that
	// can disagree, and keeps same-site honest in both directions: in
	// production it is a neighbouring product under gerege.mn, whose Origin is
	// not on the list; in development it is localhost:3000 talking to another
	// port, which is.
	protection := http.NewCrossOriginProtection()
	for origin := range allowedOrigins() {
		_ = protection.AddTrustedOrigin(origin) // scheme://host by construction
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSafeMethod(r.Method) || !hasAmbientCredential(r) {
			next.ServeHTTP(w, r)
			return
		}
		origin := r.Header.Get("Origin")
		switch {
		case r.Header.Get("Sec-Fetch-Site") == "" && origin == "":
			// Neither signal, which the standard library lets through. This
			// used to be allowed here too, which meant the defence could be
			// skipped by not participating in it. A browser always sends one of
			// them on a cookie-carrying write; something that sends neither is
			// not a browser, and a client that is not a browser has no reason to
			// rely on a cookie — it can hold the same token and present it as
			// Authorization: Bearer, which does not come through here at all.
			forbid(w, noSignal)
		case protection.Check(r) == nil:
			next.ServeHTTP(w, r)
		case origin == "":
			forbid(w, noSignal)
		default:
			if _, err := url.Parse(origin); err != nil {
				forbid(w, "invalid origin")
				return
			}
			forbid(w, "origin not allowed")
		}
	})
}

const noSignal = "a cookie-authenticated request must carry Origin or Sec-Fetch-Site; " +
	"clients that are not browsers should authenticate with Authorization: Bearer"

// RequireJSONBody guards the sign-in routes against login CSRF.
//
// CSRFMiddleware stands aside when the request carries no session cookie,
// which is right for everything it defends and wrong for exactly one thing:
// signing in. A signed-out person has no cookie, so a page on another site
// could post a form at /auth/login or /auth/eid/poll with the
// attacker's own credentials — an e-ID session id and its flow token, say — and
// the browser would come back holding a session for the attacker's account.
// Whatever the person then types, uploads or signs lands in that account.
//
// A form cannot send application/json. `enctype="text/plain"` gets a body that
// parses as JSON past json.Decoder, but its Content-Type stays text/plain; a
// page that wants application/json has to use fetch, which is a CORS
// preflight, which only the origins on SafeCORSOrigins pass. So a non-empty
// body on a state-changing request must say application/json, or it is
// answered 415 before a handler reads it. An empty body is left alone: the QR
// start is posted with none, and a request with nothing in it carries no
// credentials to plant.
//
// Sec-Fetch-Site: cross-site is refused on top of that, unless Origin is on the
// same list — one header check, and it closes the empty-body request too. The
// native clients send JSON and no Sec-Fetch-Site, and are unaffected.
func RequireJSONBody(next http.Handler) http.Handler {
	allowed := allowedOrigins()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isSafeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
			origin := ""
			if u, err := url.Parse(r.Header.Get("Origin")); err == nil {
				origin = u.Scheme + "://" + u.Host
			}
			if _, ok := allowed[origin]; !ok {
				forbid(w, "cross-site request")
				return
			}
		}
		if r.ContentLength != 0 {
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mediaType != "application/json" {
				httpx.Error(w, http.StatusUnsupportedMediaType, "the request body must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// OwnNavigation reports whether a top-level GET was asked for by a page of
// this deployment.
//
// CSRFMiddleware lets every GET through, which is right for as long as a GET
// changes nothing. A few begin something on the signed-in person's behalf all
// the same — adding a sign-in method to an account starts as a navigation,
// because it ends at the provider — and the session cookie is SameSite=Lax, so
// it rides along on a link from any other site, on an address typed or pasted,
// and on a link a native shell opens in its signed-in web view. A handler of
// that kind asks here before it starts anything.
//
// Sec-Fetch-Site settles it wherever the browser sends it: same-origin is a
// page of ours, cross-site and none (no page asked at all) are not. same-site,
// and a browser too old to send the header, are decided by the Referer: its
// origin has to be on the list CORS answers with, or name the Host the request
// was sent to. No Referer is no evidence, and the answer to no evidence is no,
// for the reason CSRFMiddleware gives.
func OwnNavigation(r *http.Request) bool {
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "same-origin":
		return true
	case "cross-site", "none":
		return false
	}
	referer, err := url.Parse(r.Header.Get("Referer"))
	if err != nil || referer.Scheme == "" || referer.Host == "" {
		return false
	}
	if _, ok := allowedOrigins()[referer.Scheme+"://"+referer.Host]; ok {
		return true
	}
	return referer.Host == r.Host
}

func forbid(w http.ResponseWriter, reason string) {
	httpx.Error(w, http.StatusForbidden, "forbidden: "+reason)
}

func isSafeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}
