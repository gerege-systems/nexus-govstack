package identity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/testutil"
)

func socialKeys(t *testing.T, body map[string]any) []string {
	t.Helper()
	var keys []string
	list, _ := body["social"].([]any)
	for _, entry := range list {
		m, _ := entry.(map[string]any)
		key, _ := m["key"].(string)
		if start, _ := m["start_url"].(string); !strings.HasSuffix(start, "/api/v1/auth/"+key+"/start") {
			t.Errorf("%s start_url = %q", key, start)
		}
		keys = append(keys, key)
	}
	return keys
}

// A button is offered when its switch is on and every one of its keys is set,
// and not otherwise — a button that can only fail is not an offer.
func TestSocialButtonsFollowTheSwitchAndTheKeys(t *testing.T) {
	t.Setenv("GITHUB_LOGIN_CLIENT_ID", "gh-id")
	t.Setenv("GITHUB_LOGIN_CLIENT_SECRET", "gh-secret")
	t.Setenv("FACEBOOK_LOGIN_CLIENT_ID", "fb-id")
	t.Setenv("FACEBOOK_LOGIN_CLIENT_SECRET", "")

	t.Setenv("AUTH_GITHUB_LOGIN", "false")
	t.Setenv("AUTH_FACEBOOK_LOGIN", "true")
	if got := socialKeys(t, ssoConfigOf(t, New(Deps{}))); len(got) != 0 {
		t.Fatalf("social = %v, want none: GitHub is off and Facebook has no secret", got)
	}

	t.Setenv("AUTH_GITHUB_LOGIN", "true")
	if got := socialKeys(t, ssoConfigOf(t, New(Deps{}))); len(got) != 1 || got[0] != "github" {
		t.Fatalf("social = %v, want [github]", got)
	}

	// Federation closes them with Google.
	server := New(Deps{SSO: federation.New(federation.Config{
		Issuer: "https://open.gerege.mn", ClientID: "aimag",
		RedirectURI: "https://aimag.gerege.mn" + federation.CallbackPath,
	})})
	if got := socialKeys(t, ssoConfigOf(t, server)); len(got) != 0 {
		t.Fatalf("social = %v on a federated deployment", got)
	}
}

func TestSocialRoutesRefuseWhenOff(t *testing.T) {
	t.Setenv("AUTH_X_LOGIN", "false")
	x := socialByKey(t, "x")
	for name, handler := range map[string]http.HandlerFunc{
		"start":    New(Deps{}).socialStart(x),
		"callback": New(Deps{}).socialCallback(x),
	} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/x/"+name, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", name, rec.Code)
		}
	}
}

// Apple's answer is a cross-site POST, which carries no Lax cookie. It is
// turned into a GET on the same callback, which does, with the name Apple
// posts only on a first sign-in.
func TestAppleFormPostBecomesAGetOnTheSameCallback(t *testing.T) {
	form := url.Values{
		"code":  {"c-1"},
		"state": {"s-1"},
		"user":  {`{"name":{"firstName":"Бат","lastName":"Дорж"},"email":"x@privaterelay.appleid.com"}`},
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/apple/callback", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	AppleFormPost(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303 so the browser follows with a GET", rec.Code)
	}
	target, _ := url.Parse(rec.Header().Get("Location"))
	q := target.Query()
	if target.Path != "/api/v1/auth/apple/callback" || q.Get("code") != "c-1" || q.Get("state") != "s-1" {
		t.Errorf("location = %s", target)
	}
	if len(q) != 2 {
		t.Errorf("location = %s, want the code and the state and nothing about the person", target)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].Path != target.Path {
		t.Fatalf("cookies = %v, want the name in one HttpOnly cookie on the callback", cookies)
	}
	back := httptest.NewRequest(http.MethodGet, target.String(), nil)
	back.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	if name := takeAppleName(rec, back); name != "Бат Дорж" {
		t.Errorf("name = %q", name)
	}
	if cleared := rec.Result().Cookies(); len(cleared) != 1 || cleared[0].MaxAge >= 0 {
		t.Errorf("cookies = %v, want the name cleared once read", cleared)
	}
}

func socialByKey(t *testing.T, key string) federation.Social {
	t.Helper()
	for _, s := range federation.Socials {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("no provider %q", key)
	return federation.Social{}
}

// A first sign-in parks the identity for e-ID; the address goes with it only
// when the provider verified it. Facebook's never is.
func TestAFirstSocialSignInParksOnlyAVerifiedEmail(t *testing.T) {
	pool := testutil.DB(t)

	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{"access_token": "at"})
	}))
	t.Cleanup(token.Close)

	t.Setenv("AUTH_FACEBOOK_LOGIN", "true")
	t.Setenv("FACEBOOK_LOGIN_CLIENT_ID", "fb-id")
	for _, verified := range []bool{false, true} {
		subject := "social-probe-" + secrethash.Hex(t.Name())[:8]
		if verified {
			subject += "-v"
		}
		s := federation.Social{Key: "facebook", Name: "Facebook", Issuer: "facebook-test",
			Setting: settings.FacebookLogin, Credentials: []string{credentials.FacebookClientID},
			Build: func(values []string, redirectURI string) (federation.Provider, error) {
				return &federation.OAuth2{AuthURL: "https://provider.invalid/auth", TokenURL: token.URL,
					ClientID: values[0], RedirectURI: redirectURI,
					Profile: func(context.Context, *http.Client, string) (*federation.Identity, error) {
						return &federation.Identity{Subject: subject, Name: "Бат", Email: "bat@example.mn", EmailVerified: verified}, nil
					}}, nil
			}}
		server := New(Deps{DB: pool})

		start := httptest.NewRecorder()
		server.socialStart(s)(start, httptest.NewRequest(http.MethodGet, "/api/v1/auth/facebook/start", nil))
		if start.Code != http.StatusFound {
			t.Fatalf("start status = %d", start.Code)
		}
		state := mustQuery(t, start.Header().Get("Location")).Get("state")

		callback := httptest.NewRequest(http.MethodGet, "/api/v1/auth/facebook/callback?code=c&state="+url.QueryEscape(state), nil)
		for _, c := range start.Result().Cookies() {
			callback.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		server.socialCallback(s)(rec, callback)
		bind := mustQuery(t, rec.Header().Get("Location")).Get("b")
		if bind == "" {
			t.Fatalf("callback went to %s, want the e-ID binding", rec.Header().Get("Location"))
		}
		var email *string
		if err := pool.QueryRow(context.Background(),
			`SELECT email FROM registry.identity_binding_sessions WHERE token_hash = $1`, secrethash.Hex(bind)).Scan(&email); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DELETE FROM registry.identity_binding_sessions WHERE token_hash = $1`, secrethash.Hex(bind))
		})
		if verified != (email != nil && *email == "bat@example.mn") {
			t.Errorf("verified = %v, parked email = %v", verified, email)
		}
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}
