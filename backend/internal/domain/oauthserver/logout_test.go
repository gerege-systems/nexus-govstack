package oauthserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
)

// RP-initiated logout against a real database, for the same reason the rest of
// the flow tests are: the client's registered return addresses live in a
// column, and matching against them is the whole security of the endpoint.
//
//	TEST_DATABASE_URL=postgres://... go test ./internal/domain/oauthserver/...

// recordingEnder stands in for the platform session store.
type recordingEnder struct{ revoked []string }

func (r *recordingEnder) Revoke(_ context.Context, token string) error {
	r.revoked = append(r.revoked, token)
	return nil
}

// endSession drives the endpoint with a session cookie, as a browser would.
func (f *fixture) endSession(t *testing.T, params url.Values) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/oauth2/logout?"+params.Encode(), nil)
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session"})
	rec := httptest.NewRecorder()
	f.provider.HandleEndSession(rec, req)
	return rec.Code, rec.Header().Get("Location")
}

// client_id and a registered post_logout_redirect_uri are both public — the
// client's own sign-out link carries them — so the pair proves nothing about
// who is asking. It is answered with the sign-in page, not a revocation.
func TestEndSessionWithOnlyARegisteredAddressAsksBeforeEnding(t *testing.T) {
	f := newFixture(t, func(c *Client) {
		c.PostLogoutRedirectURIs = []string{"https://client.test/"}
	})
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	status, location := f.endSession(t, url.Values{
		"client_id":                {f.client.ClientID},
		"post_logout_redirect_uri": {"https://client.test/"},
		"state":                    {"state-xyz"},
	})

	if status != http.StatusFound {
		t.Fatalf("status = %d, want a redirect", status)
	}
	if want := testIssuer + "/login?logout=confirm"; location != want {
		t.Errorf("Location = %q, want %q", location, want)
	}
	if len(ender.revoked) != 0 {
		t.Errorf("revoked = %v, want the session left alone", ender.revoked)
	}
}

// resolvingEnder is a session store that can also say whose session a token
// is, which is what lets the provider compare the hint's sub with the browser.
type resolvingEnder struct {
	recordingEnder
	userID string
}

func (r *resolvingEnder) Resolve(_ context.Context, _ string) (auth.UserClaims, error) {
	return auth.UserClaims{UserID: r.userID}, nil
}

// A hint this provider signed for one account must not end another's session:
// anybody with a valid id_token of their own could otherwise sign out whoever
// they send the link to.
func TestEndSessionWithAHintForSomebodyElseEndsNothing(t *testing.T) {
	f := newFixture(t, func(c *Client) {
		c.PostLogoutRedirectURIs = []string{"https://client.test/"}
	})
	ender := &resolvingEnder{userID: "somebody-else"}
	f.provider.AttachSessionEnder(ender)

	idToken, err := f.provider.mintIDToken(context.Background(), f.client, f.workspaceID, f.userID,
		[]string{"openid"}, "", time.Now(), nil)
	if err != nil {
		t.Fatalf("mint id_token: %v", err)
	}
	status, location := f.endSession(t, url.Values{
		"id_token_hint":            {idToken},
		"post_logout_redirect_uri": {"https://client.test/"},
	})
	if status != http.StatusFound || location != testIssuer+"/login?logout=confirm" {
		t.Fatalf("status = %d, Location = %q, want the sign-in page", status, location)
	}
	if len(ender.revoked) != 0 {
		t.Errorf("revoked = %v, want nothing ended", ender.revoked)
	}

	// The same hint, when the session really is that person's.
	own := &resolvingEnder{userID: f.userID}
	f.provider.AttachSessionEnder(own)
	status, location = f.endSession(t, url.Values{
		"id_token_hint":            {idToken},
		"post_logout_redirect_uri": {"https://client.test/"},
	})
	if status != http.StatusFound || location != "https://client.test/" {
		t.Fatalf("status = %d, Location = %q, want the registered address", status, location)
	}
	if len(own.revoked) != 1 {
		t.Errorf("revoked = %v, want the session ended", own.revoked)
	}
}

// The one thing this endpoint must never do. A logout URL is one a client hands
// out freely, so anybody can put a post_logout_redirect_uri on it; following an
// unregistered one would make the provider forward browsers wherever a phishing
// page asked.
func TestEndSessionRefusesAnUnregisteredReturnAddress(t *testing.T) {
	f := newFixture(t, func(c *Client) {
		c.PostLogoutRedirectURIs = []string{"https://client.test/"}
	})
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	status, location := f.endSession(t, url.Values{
		"client_id":                {f.client.ClientID},
		"post_logout_redirect_uri": {"https://phishing.example/"},
	})

	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want the redirect refused", status)
	}
	if location != "" {
		t.Errorf("Location = %q, want no redirect at all", location)
	}
	// And still signed in. A client_id is public and the address matched
	// nothing that client registered, so nothing in the request shows a
	// relying party asked — which is exactly what a page forcing a sign-out
	// through a top-level GET looks like.
	if len(ender.revoked) != 0 {
		t.Errorf("revoked = %v, want the session left alone", ender.revoked)
	}
}

// A signed id_token_hint proves a relying party asked even when the return
// address it named is refused: the session ends, only the redirect does not.
func TestEndSessionWithAVouchedHintEndsTheSessionEvenWhenTheRedirectIsRefused(t *testing.T) {
	f := newFixture(t, func(c *Client) {
		c.PostLogoutRedirectURIs = []string{"https://client.test/"}
	})
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	idToken, err := f.provider.mintIDToken(context.Background(), f.client, f.workspaceID, f.userID,
		[]string{"openid"}, "", time.Now(), nil)
	if err != nil {
		t.Fatalf("mint id_token: %v", err)
	}
	status, _ := f.endSession(t, url.Values{
		"id_token_hint":            {idToken},
		"post_logout_redirect_uri": {"https://phishing.example/"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want the redirect refused", status)
	}
	if len(ender.revoked) != 1 {
		t.Errorf("revoked = %v, want the session ended anyway", ender.revoked)
	}
}

// Naming no client is naming no list of return addresses, so there is nothing
// an unregistered address could be matched against.
func TestEndSessionRefusesAReturnAddressWithNoClient(t *testing.T) {
	f := newFixture(t)
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	status, _ := f.endSession(t, url.Values{
		"post_logout_redirect_uri": {"https://client.test/"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want the redirect refused", status)
	}
	if len(ender.revoked) != 0 {
		t.Errorf("revoked = %v, want the session left alone", ender.revoked)
	}
}

// The attack the endpoint must not enable: a bare top-level GET, which any
// page on the web can send a browser on and which carries the Lax session
// cookie. Nothing in it shows a relying party asked, so the session stays and
// the person is shown where they could sign out themselves.
func TestEndSessionWithNothingToVouchForItLeavesTheSessionAlone(t *testing.T) {
	f := newFixture(t)
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	for name, params := range map[string]url.Values{
		"bare":           {},
		"client_id only": {"client_id": {f.client.ClientID}},
	} {
		status, location := f.endSession(t, params)
		if status != http.StatusFound {
			t.Fatalf("%s: status = %d, want a redirect", name, status)
		}
		if want := testIssuer + "/login?logout=confirm"; location != want {
			t.Errorf("%s: Location = %q, want %q", name, location, want)
		}
		if len(ender.revoked) != 0 {
			t.Errorf("%s: revoked = %v, want the session left alone", name, ender.revoked)
		}
	}
}

// A logout with nowhere to go, from a relying party that proves it asked,
// still logs out and lands the person on the platform they signed out of.
func TestEndSessionWithoutAReturnAddressLandsOnTheIssuer(t *testing.T) {
	f := newFixture(t)
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	idToken, err := f.provider.mintIDToken(context.Background(), f.client, f.workspaceID, f.userID,
		[]string{"openid"}, "", time.Now(), nil)
	if err != nil {
		t.Fatalf("mint id_token: %v", err)
	}
	status, location := f.endSession(t, url.Values{"id_token_hint": {idToken}})
	if status != http.StatusFound {
		t.Fatalf("status = %d, want a redirect", status)
	}
	if location != testIssuer+"/" {
		t.Errorf("Location = %q, want the issuer", location)
	}
	if len(ender.revoked) != 1 {
		t.Errorf("revoked = %v, want the session ended", ender.revoked)
	}
}

// A conformant relying party sends an id_token_hint and may send no client_id
// at all, so the hint has to be enough to work out whose return addresses to
// match against.
func TestEndSessionResolvesTheClientFromAnIDTokenHint(t *testing.T) {
	f := newFixture(t, func(c *Client) {
		c.PostLogoutRedirectURIs = []string{"https://client.test/"}
	})
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	ctx := context.Background()
	idToken, err := f.provider.mintIDToken(ctx, f.client, f.workspaceID, f.userID,
		[]string{"openid"}, "", time.Now(), nil)
	if err != nil {
		t.Fatalf("mint id_token: %v", err)
	}

	status, location := f.endSession(t, url.Values{
		"id_token_hint":            {idToken},
		"post_logout_redirect_uri": {"https://client.test/"},
	})
	if status != http.StatusFound {
		t.Fatalf("status = %d, want a redirect", status)
	}
	if location != "https://client.test/" {
		t.Errorf("Location = %q", location)
	}
	if len(ender.revoked) != 1 {
		t.Errorf("revoked = %v, want the session ended", ender.revoked)
	}
}

// A hint that does not verify is ignored rather than believed. Believing one
// would let anybody name any client by writing a token, which is the whole
// point of checking the signature.
func TestEndSessionIgnoresAnUnverifiableHint(t *testing.T) {
	f := newFixture(t, func(c *Client) {
		c.PostLogoutRedirectURIs = []string{"https://client.test/"}
	})
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	ctx := context.Background()
	idToken, err := f.provider.mintIDToken(ctx, f.client, f.workspaceID, f.userID,
		[]string{"openid"}, "", time.Now(), nil)
	if err != nil {
		t.Fatalf("mint id_token: %v", err)
	}
	// Flip the *first* character of the signature. The last one carries unused
	// trailing bits — two base64url characters can decode to the same bytes
	// there, so changing it is not reliably a change to the signature.
	dot := strings.LastIndex(idToken, ".")
	first := idToken[dot+1]
	replacement := byte('A')
	if first == 'A' {
		replacement = 'B'
	}
	tampered := idToken[:dot+1] + string(replacement) + idToken[dot+2:]

	status, _ := f.endSession(t, url.Values{
		"id_token_hint":            {tampered},
		"post_logout_redirect_uri": {"https://client.test/"},
	})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want the unverified hint to buy the caller nothing", status)
	}
	if len(ender.revoked) != 0 {
		t.Errorf("revoked = %v, want a forged hint to end nothing", ender.revoked)
	}
}

// The sign-in screen asks who is behind an authorization request before
// anybody has signed in, so this is unauthenticated and deliberately narrow.
func TestClientInfoNamesTheClientAndNothingElse(t *testing.T) {
	f := newFixture(t)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/oauth2/client-info?client_id="+f.client.ClientID, nil)
	rec := httptest.NewRecorder()
	f.provider.HandleClientInfo(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["client_name"] != f.client.ClientName {
		t.Errorf("client_name = %q, want %q", body["client_name"], f.client.ClientName)
	}
	// Everything else about a client belongs to the workspace that owns it.
	for _, leaked := range []string{"redirect_uris", "scopes", "grant_types", "workspace_id", "client_secret"} {
		if _, present := body[leaked]; present {
			t.Errorf("%s is exposed on an unauthenticated endpoint", leaked)
		}
	}
}

// An unknown client and a disabled one answer identically, so the endpoint
// cannot be used to sort real client_ids from invented ones by their error.
func TestClientInfoDoesNotDistinguishUnknownFromDisabled(t *testing.T) {
	f := newFixture(t)

	// Disabled after the fact, not at registration: CreateClient does not
	// insert the column — a client is registered live and switched off later,
	// which is the only order the developer portal offers.
	disabled := *f.client
	disabled.Disabled = true
	if _, err := f.provider.store.UpdateClient(context.Background(), f.workspaceID, &disabled); err != nil {
		t.Fatalf("disable the client: %v", err)
	}

	answers := map[string]string{}
	for name, clientID := range map[string]string{
		"disabled": f.client.ClientID,
		"unknown":  "app_never_registered_" + NewIdentifier(8),
	} {
		rec := httptest.NewRecorder()
		f.provider.HandleClientInfo(rec,
			httptest.NewRequest(http.MethodGet, "/api/v1/oauth2/client-info?client_id="+clientID, nil))
		answers[name] = rec.Result().Status + " " + rec.Body.String()
	}
	if answers["disabled"] != answers["unknown"] {
		t.Errorf("a disabled client answers %q and an unknown one %q", answers["disabled"], answers["unknown"])
	}
}

// A hint long past its expiry no longer vouches: an id_token that leaked a
// week ago must not end somebody's session from a cross-site GET. One still
// inside logoutHintGrace does — a relying party logs out with the token it was
// handed at sign-in, which is usually expired by then.
func TestEndSessionDoesNotBelieveAHintLongExpired(t *testing.T) {
	f := newFixture(t)
	ender := &recordingEnder{}
	f.provider.AttachSessionEnder(ender)

	stale, err := f.provider.mintIDToken(context.Background(), f.client, f.workspaceID, f.userID,
		[]string{"openid"}, "", time.Now().Add(-7*24*time.Hour), nil)
	if err != nil {
		t.Fatalf("mint id_token: %v", err)
	}
	status, location := f.endSession(t, url.Values{"id_token_hint": {stale}})
	if status != http.StatusFound || location != testIssuer+"/login?logout=confirm" || len(ender.revoked) != 0 {
		t.Fatalf("a week-old hint vouched for a logout: %d %q revoked=%v", status, location, ender.revoked)
	}

	recent, err := f.provider.mintIDToken(context.Background(), f.client, f.workspaceID, f.userID,
		[]string{"openid"}, "", time.Now().Add(-3*time.Hour), nil)
	if err != nil {
		t.Fatalf("mint id_token: %v", err)
	}
	if f.endSession(t, url.Values{"id_token_hint": {recent}}); len(ender.revoked) != 1 {
		t.Errorf("a hint expired two hours ago did not vouch: revoked=%v", ender.revoked)
	}
}
