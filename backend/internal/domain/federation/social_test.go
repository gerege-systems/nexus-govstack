package federation

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func appleTestKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// A .p8 pasted into an env file comes with its newlines escaped, and into a
// single-line admin field with them gone. All three are the same key.
func TestAppleKeyParsesHoweverItWasPasted(t *testing.T) {
	key, p8 := appleTestKey(t)
	for name, raw := range map[string]string{
		"pem":       p8,
		"escaped":   strings.ReplaceAll(p8, "\n", `\n`),
		"flattened": strings.ReplaceAll(p8, "\n", ""),
	} {
		parsed, err := parseAppleKey(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !parsed.Equal(key) {
			t.Fatalf("%s: parsed a different key", name)
		}
	}
	if _, err := parseAppleKey("not a key"); err == nil {
		t.Fatal("a garbage key parsed")
	}
}

func TestAppleClientSecretIsAnES256JWTForThisServicesID(t *testing.T) {
	key, _ := appleTestKey(t)
	now := time.Unix(1_800_000_000, 0)
	secret, err := appleClientSecret(key, "TEAM123456", "KEY1234567", "mn.gerege.login", now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(secret, ".")
	if len(parts) != 3 {
		t.Fatalf("not a compact JWS: %q", secret)
	}
	var header map[string]string
	var claims map[string]any
	decode := func(part string, into any) {
		raw, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil || json.Unmarshal(raw, into) != nil {
			t.Fatalf("decode %q: %v", part, err)
		}
	}
	decode(parts[0], &header)
	decode(parts[1], &claims)
	if header["alg"] != "ES256" || header["kid"] != "KEY1234567" {
		t.Errorf("header = %v", header)
	}
	if claims["iss"] != "TEAM123456" || claims["sub"] != "mn.gerege.login" || claims["aud"] != AppleIssuer {
		t.Errorf("claims = %v", claims)
	}
	if exp := claims["exp"].(float64); int64(exp) != now.Add(5*time.Minute).Unix() {
		t.Errorf("exp = %v", exp)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if len(sig) != 64 {
		t.Fatalf("signature is %d bytes, want r||s = 64", len(sig))
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&key.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the signature does not verify under the team's key")
	}
}

func TestAppleAsksForFormPostAndIsBuiltOnce(t *testing.T) {
	_, p8 := appleTestKey(t)
	values := []string{"mn.gerege.login", "TEAM123456", "KEY1234567", p8}
	first, err := newApple(values, "https://nexus.example/api/v1/auth/apple/callback")
	if err != nil {
		t.Fatal(err)
	}
	cfg := first.(*Client).Config()
	if cfg.Issuer != AppleIssuer || cfg.AuthParams["response_mode"] != "form_post" || cfg.ClientSecretFunc == nil {
		t.Errorf("config = %+v", cfg)
	}
	again, _ := newApple(values, "https://nexus.example/api/v1/auth/apple/callback")
	if again != first {
		t.Error("the same credentials built a second client, and a second discovery fetch with it")
	}
}

// Apple's token endpoint takes the secret in the body only, and Apple sends
// email_verified as the string "true".
func TestAppleSecretIsPostedAndAStringVerifiedCounts(t *testing.T) {
	provider := newFakeProvider(t)
	provider.claims = map[string]any{"nonce": "n", "email": "x@privaterelay.appleid.com", "email_verified": "true"}
	client := provider.client(func(c *Config) {
		c.ClientSecretFunc = func() (string, error) { return "minted-jwt", nil }
	})
	identity, err := client.Exchange(context.Background(), "code", strings.Repeat("v", 43), "n")
	if err != nil {
		t.Fatal(err)
	}
	if provider.sawSecret != "minted-jwt" || provider.sawBasicAuth != "" {
		t.Errorf("secret in body = %q, basic = %q", provider.sawSecret, provider.sawBasicAuth)
	}
	if !identity.EmailVerified {
		t.Error(`email_verified "true" was not read as verified`)
	}
}

func TestAppleNameComesFromTheFirstSignInsUserField(t *testing.T) {
	if got := AppleName(`{"name":{"firstName":"Бат","lastName":"Дорж"},"email":"a@b.c"}`); got != "Бат Дорж" {
		t.Errorf("name = %q", got)
	}
	if got := AppleName("garbage"); got != "" {
		t.Errorf("name = %q", got)
	}
}

// stubOAuth2 is one provider's token and API endpoints in-process.
type stubOAuth2 struct {
	server            *httptest.Server
	form              url.Values
	basic, accept, ua string
	tokenAnswer       any
	paths             map[string]any
	sawProof          string
}

func newStubOAuth2(t *testing.T) *stubOAuth2 {
	s := &stubOAuth2{tokenAnswer: map[string]any{"access_token": "at-1"}, paths: map[string]any{}}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			_ = r.ParseForm()
			s.form, s.basic, s.accept = r.PostForm, r.Header.Get("Authorization"), r.Header.Get("Accept")
			writeJSON(w, s.tokenAnswer)
			return
		}
		if r.Header.Get("Authorization") != "Bearer at-1" {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		s.ua, s.sawProof = r.Header.Get("User-Agent"), r.URL.Query().Get("appsecret_proof")
		answer, ok := s.paths[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, answer)
	}))
	t.Cleanup(s.server.Close)
	return s
}

func pointAt(t *testing.T, vars []*string, values []string) {
	for i, v := range vars {
		old := *v
		*v = values[i]
		t.Cleanup(func() { *v = old })
	}
}

func TestFacebookAuthorizeExchangeAndProfile(t *testing.T) {
	stub := newStubOAuth2(t)
	pointAt(t, []*string{&facebookAuthURL, &facebookTokenURL, &facebookGraphURL},
		[]string{stub.server.URL + "/dialog", stub.server.URL + "/token", stub.server.URL})
	stub.paths["/me"] = map[string]any{"id": "1001", "name": "Бат", "email": "bat@example.mn"}

	provider, _ := newFacebook([]string{"app-id", "app-secret"}, "https://nexus.example/api/v1/auth/facebook/callback")
	request, err := provider.BeginAuthorization(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(request.URL)
	q := u.Query()
	sum := sha256.Sum256([]byte(request.CodeVerifier))
	if u.Path != "/dialog" || q.Get("client_id") != "app-id" || q.Get("state") != request.State ||
		q.Get("redirect_uri") != "https://nexus.example/api/v1/auth/facebook/callback" ||
		q.Get("response_type") != "code" || q.Get("scope") != "public_profile email" ||
		q.Get("code_challenge") != b64(sum[:]) || q.Get("code_challenge_method") != "S256" {
		t.Errorf("authorize URL = %s", request.URL)
	}

	identity, err := provider.Exchange(context.Background(), "code-1", request.CodeVerifier, "")
	if err != nil {
		t.Fatal(err)
	}
	if stub.form.Get("client_secret") != "app-secret" || stub.basic != "" ||
		stub.form.Get("code_verifier") != request.CodeVerifier || stub.form.Get("code") != "code-1" {
		t.Errorf("token request form = %v basic = %q", stub.form, stub.basic)
	}
	mac := hmac.New(sha256.New, []byte("app-secret"))
	mac.Write([]byte("at-1"))
	if stub.sawProof != hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("appsecret_proof = %q", stub.sawProof)
	}
	if identity.Subject != "1001" || identity.Name != "Бат" {
		t.Errorf("identity = %+v", identity)
	}
	// Facebook never says it verified the address, so it is never trusted.
	if identity.EmailVerified {
		t.Error("a Facebook email counted as verified")
	}
}

func TestFacebookErrorObjectIsReported(t *testing.T) {
	stub := newStubOAuth2(t)
	pointAt(t, []*string{&facebookTokenURL}, []string{stub.server.URL + "/token"})
	stub.tokenAnswer = map[string]any{"error": map[string]any{"message": "Invalid verification code"}}
	provider, _ := newFacebook([]string{"id", "secret"}, "https://x.example/cb")
	if _, err := provider.Exchange(context.Background(), "bad", "v", ""); err == nil ||
		!strings.Contains(err.Error(), "Invalid verification code") {
		t.Fatalf("err = %v", err)
	}
}

func TestXAuthenticatesWithBasicAndGivesNoEmail(t *testing.T) {
	stub := newStubOAuth2(t)
	pointAt(t, []*string{&xTokenURL, &xAPIURL}, []string{stub.server.URL + "/token", stub.server.URL})
	stub.paths["/users/me"] = map[string]any{"data": map[string]any{"id": "42", "name": "", "username": "bat"}}

	provider, _ := newX([]string{"x-id", "x-secret"}, "https://x.example/cb")
	identity, err := provider.Exchange(context.Background(), "code", "verifier", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stub.basic, "Basic ") || stub.form.Get("client_secret") != "" {
		t.Errorf("basic = %q, secret in body = %q", stub.basic, stub.form.Get("client_secret"))
	}
	if identity.Subject != "42" || identity.Name != "bat" || identity.Email != "" {
		t.Errorf("identity = %+v", identity)
	}
}

func TestGitHubTrustsOnlyAVerifiedPrimaryEmail(t *testing.T) {
	for _, tc := range []struct {
		name     string
		emails   []map[string]any
		want     string
		verified bool
	}{
		{"verified primary", []map[string]any{
			{"email": "other@example.mn", "primary": false, "verified": true},
			{"email": "bat@example.mn", "primary": true, "verified": true},
		}, "bat@example.mn", true},
		{"unverified primary", []map[string]any{
			{"email": "bat@example.mn", "primary": true, "verified": false},
		}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newStubOAuth2(t)
			pointAt(t, []*string{&githubTokenURL, &githubAPIURL}, []string{stub.server.URL + "/token", stub.server.URL})
			// The public profile email is a field anybody types; it must not
			// stand in for a verified one.
			stub.paths["/user"] = map[string]any{"id": 9001, "login": "bat", "name": "Бат", "email": "typed@example.mn"}
			stub.paths["/user/emails"] = tc.emails

			provider, _ := newGitHub([]string{"gh-id", "gh-secret"}, "https://x.example/cb")
			identity, err := provider.Exchange(context.Background(), "code", "verifier", "")
			if err != nil {
				t.Fatal(err)
			}
			if stub.accept != "application/json" || stub.ua == "" || stub.form.Get("client_secret") != "gh-secret" {
				t.Errorf("accept = %q ua = %q form = %v", stub.accept, stub.ua, stub.form)
			}
			if identity.Subject != "9001" || identity.Email != tc.want || identity.EmailVerified != tc.verified {
				t.Errorf("identity = %+v", identity)
			}
		})
	}
}

// GitHub answers a refused code with 200 and an error beside no token.
func TestGitHubRefusalWithStatusOKIsAnError(t *testing.T) {
	stub := newStubOAuth2(t)
	pointAt(t, []*string{&githubTokenURL}, []string{stub.server.URL + "/token"})
	stub.tokenAnswer = map[string]any{"error": "bad_verification_code"}
	provider, _ := newGitHub([]string{"id", "secret"}, "https://x.example/cb")
	if _, err := provider.Exchange(context.Background(), "bad", "v", ""); err == nil ||
		!strings.Contains(err.Error(), "bad_verification_code") {
		t.Fatalf("err = %v", err)
	}
}

func TestSocialIsOfferedOnlyWithEveryCredential(t *testing.T) {
	var github Social
	for _, s := range Socials {
		if s.Key == "github" {
			github = s
		}
	}
	t.Setenv("GITHUB_LOGIN_CLIENT_ID", "gh-id")
	t.Setenv("GITHUB_LOGIN_CLIENT_SECRET", "")
	if p, err := github.Provider(); p != nil || err != nil {
		t.Fatalf("offered without a secret: %v %v", p, err)
	}
	t.Setenv("GITHUB_LOGIN_CLIENT_SECRET", "gh-secret")
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.example")
	t.Setenv("SSO_ISSUER", "")
	p, err := github.Provider()
	if err != nil || p == nil {
		t.Fatalf("not offered with both: %v", err)
	}
	if got := p.(*OAuth2).RedirectURI; got != "https://nexus.example/api/v1/auth/github/callback" {
		t.Errorf("redirect = %q", got)
	}
}
