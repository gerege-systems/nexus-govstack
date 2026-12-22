package emailverify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The address is handed to a sending service as a recipient. Anything with
// structure in it — a display name, a comma, a newline — is a way to append a
// second recipient, so it is refused rather than cleaned up.
func TestNormalizeEmailRefusesAnythingButAPlainAddress(t *testing.T) {
	valid := map[string]string{
		"user@example.com":       "user@example.com",
		"  User@Example.COM  ":   "user@example.com",
		"first.last+tag@mail.mn": "first.last+tag@mail.mn",
	}
	for input, want := range valid {
		got, err := NormalizeEmail(input)
		if err != nil {
			t.Errorf("NormalizeEmail(%q) returned %v, want it accepted", input, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeEmail(%q) = %q, want %q", input, got, want)
		}
	}

	rejected := []string{
		"",
		"   ",
		"not-an-address",
		"Ops <ops@example.com>",
		"a@example.com, b@example.com",
		"a@example.com\r\nBcc: victim@example.com",
		"a@example.com\nSubject: forged",
		"a@b@example.com",
		strings.Repeat("a", 315) + "@example.com",
	}
	for _, input := range rejected {
		if got, err := NormalizeEmail(input); err == nil {
			t.Errorf("NormalizeEmail(%q) accepted it as %q, want a refusal", input, got)
		}
	}
}

// token_hash is still unique and required, so every row gets a random
// placeholder. Two sends must never collide on it, and the column holds a
// digest, never the value itself.
func TestReferencesAreUniqueAndStoredOnlyAsHashes(t *testing.T) {
	seen := map[string]struct{}{}
	for i := 0; i < 64; i++ {
		ref, err := randomRef()
		if err != nil {
			t.Fatalf("randomRef failed: %v", err)
		}
		if _, duplicate := seen[ref]; duplicate {
			t.Fatalf("randomRef repeated itself: %q", ref)
		}
		seen[ref] = struct{}{}

		hash := hashSecret(ref)
		if hash == ref {
			t.Fatal("the stored hash is the reference itself")
		}
		if len(hash) != 64 {
			t.Fatalf("hash is %d characters, the column holds 64", len(hash))
		}
		if hashSecret(ref) != hash {
			t.Fatal("hashing the same reference twice gave two answers")
		}
	}
}

func TestProviderURLIsOverridable(t *testing.T) {
	t.Setenv("EMAIL_VERIFY_BASE_URL", "")
	if got := ProviderURL(); got != "https://verify.gecloud.mn/v1/verify" {
		t.Errorf("ProviderURL() = %q, want the gecloud default", got)
	}
	t.Setenv("EMAIL_VERIFY_BASE_URL", "https://verify.internal/api/verify/")
	if got := ProviderURL(); got != "https://verify.internal/api/verify" {
		t.Errorf("ProviderURL() = %q, want the trailing slash trimmed", got)
	}
}

// Without a key nothing can be sent, and that is an operator's problem rather
// than the caller's — worth its own error so the screen can say which.
func TestConfiguredFollowsTheKey(t *testing.T) {
	t.Setenv("EMAIL_VERIFY_API_KEY", "")
	if Configured() {
		t.Error("Configured() is true with no key set")
	}
	t.Setenv("EMAIL_VERIFY_API_KEY", "   ")
	if Configured() {
		t.Error("Configured() is true for a key of spaces")
	}
	t.Setenv("EMAIL_VERIFY_API_KEY", "evk_test")
	if !Configured() {
		t.Error("Configured() is false with a key set")
	}
}

// reply is what the stub answers one path with.
type reply struct {
	status     int
	body       string
	retryAfter string
}

// stubProvider stands in for verify.gecloud.mn and records what it was asked
// on each path, so a test can assert on the request as well as on the answer.
type stubProvider struct {
	mu       sync.Mutex
	replies  map[string]reply
	calls    map[string]int
	payloads map[string]map[string]string
	server   *httptest.Server
}

func newStubProvider(t *testing.T) *stubProvider {
	t.Helper()
	stub := &stubProvider{
		replies: map[string]reply{
			"/send":   {status: http.StatusOK, body: `{"request_id":"req_123"}`},
			"/check":  {status: http.StatusOK, body: `{"status":"approved"}`},
			"/health": {status: http.StatusOK, body: `{"ok":true}`},
		},
		calls:    map[string]int{},
		payloads: map[string]map[string]string{},
	}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		_ = json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&payload)

		stub.mu.Lock()
		stub.calls[r.URL.Path]++
		stub.payloads[r.URL.Path] = payload
		answer, known := stub.replies[r.URL.Path]
		stub.mu.Unlock()

		if r.Header.Get("X-API-Key") != "evk_test" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		if !known || r.Method != http.MethodPost && r.URL.Path != "/health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path != "/health" && r.Header.Get("Content-Type") != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		if answer.retryAfter != "" {
			w.Header().Set("Retry-After", answer.retryAfter)
		}
		w.WriteHeader(answer.status)
		_, _ = w.Write([]byte(answer.body))
	}))
	t.Cleanup(stub.server.Close)
	t.Setenv("EMAIL_VERIFY_BASE_URL", stub.server.URL)
	t.Setenv("EMAIL_VERIFY_API_KEY", "evk_test")
	return stub
}

func (s *stubProvider) set(path string, answer reply) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replies[path] = answer
}

func (s *stubProvider) seen(path string) (int, map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[path], s.payloads[path]
}

func bareService() *Service { return &Service{http: &http.Client{Timeout: upstreamTimeout}} }

// requestSend is where somebody else's status codes become this package's
// errors, and that mapping is the contract every caller reads: a bad address is
// final, a rejected key is the operator's problem, a rate limit and a failure
// upstream are worth retrying.
func TestUpstreamStatusCodesBecomeErrorsCallersCanActOn(t *testing.T) {
	isInvalid := func(t *testing.T, err error) {
		var invalidErr *InvalidError
		if !errors.As(err, &invalidErr) {
			t.Fatalf("got %v, want an InvalidError", err)
		}
	}
	is := func(want error) func(t *testing.T, err error) {
		return func(t *testing.T, err error) {
			if !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		}
	}
	cases := []struct {
		name   string
		answer reply
		assert func(t *testing.T, err error)
	}{
		{"a malformed address is the caller's mistake",
			reply{status: http.StatusBadRequest, body: `{"error":"invalid_email"}`}, isInvalid},
		{"an unprocessable request is the caller's mistake too",
			reply{status: http.StatusUnprocessableEntity, body: `{"message":"bad channel"}`}, isInvalid},
		{"a rejected key is not the caller's fault",
			reply{status: http.StatusUnauthorized, body: `{"error":"unauthorized"}`}, is(ErrUnauthorizedKey)},
		{"a disabled key is not the caller's fault either",
			reply{status: http.StatusForbidden, body: `{"error":"forbidden"}`}, is(ErrUnauthorizedKey)},
		{"a rate limit carries the provider's own wait",
			reply{status: http.StatusTooManyRequests, body: `{"error":"rate_limited"}`, retryAfter: "90"},
			func(t *testing.T, err error) {
				var limited *RateLimitedError
				if !errors.As(err, &limited) {
					t.Fatalf("got %v, want a RateLimitedError", err)
				}
				if limited.RetryAfter != 90*time.Second {
					t.Fatalf("Retry-After is %v, want the provider's 90s", limited.RetryAfter)
				}
			}},
		{"a failure to send is retryable",
			reply{status: http.StatusBadGateway, body: `{"error":"send_failed"}`}, is(ErrUpstream)},
		// An answer nobody documented must not be read as success: that is how
		// a verification nobody was asked for gets recorded.
		{"an unrecognised answer is not success",
			reply{status: http.StatusTeapot, body: `nope`}, is(ErrUpstream)},
		// Without a request id the code can never be checked, so a 200 that
		// carries none is a failure, not a send.
		{"an accepted send with no request id is upstream",
			reply{status: http.StatusOK, body: `{"ok":true}`}, is(ErrUpstream)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newStubProvider(t)
			stub.set("/send", tc.answer)
			_, err := bareService().requestSend(context.Background(), "user@example.com")
			tc.assert(t, err)
		})
	}
}

// The happy path: one POST to /send with the key in X-API-Key, a body naming
// the address and the e-mail channel, and the provider's request id and
// deadline are what come back.
func TestASuccessfulSendCarriesTheAddressAndReturnsTheRequestID(t *testing.T) {
	stub := newStubProvider(t)
	stub.set("/send", reply{status: http.StatusOK,
		body: `{"request_id":"req_abc","expires_at":"2026-08-09T12:00:00Z"}`})

	got, err := bareService().requestSend(context.Background(), "user@example.com")
	if err != nil {
		t.Fatalf("requestSend: %v", err)
	}
	if got.requestID != "req_abc" {
		t.Fatalf("request id came back as %q", got.requestID)
	}
	if !got.expiresAt.Equal(time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("expiry came back as %v", got.expiresAt)
	}

	calls, payload := stub.seen("/send")
	if calls != 1 {
		t.Fatalf("the provider was called %d times", calls)
	}
	want := map[string]string{"to": "user@example.com", "channel": "email"}
	if len(payload) != len(want) || payload["to"] != want["to"] || payload["channel"] != want["channel"] {
		t.Errorf("the provider was sent %v, want %v", payload, want)
	}
}

// A key the provider does not know is refused there, and the stub only
// answers 2xx to the right key in X-API-Key — so a send that succeeds above
// proves the header; this proves a wrong one is not quietly accepted.
func TestAWrongKeyIsReportedAsTheKey(t *testing.T) {
	newStubProvider(t)
	t.Setenv("EMAIL_VERIFY_API_KEY", "evk_someone_else")
	if _, err := bareService().requestSend(context.Background(), "user@example.com"); !errors.Is(err, ErrUnauthorizedKey) {
		t.Fatalf("got %v, want ErrUnauthorizedKey", err)
	}
}

// An expiry we cannot read is not worth failing a send that already happened —
// the local CodeTTL deadline stands.
func TestAnUnreadableExpiryDoesNotFailASendThatHappened(t *testing.T) {
	stub := newStubProvider(t)
	stub.set("/send", reply{status: http.StatusOK, body: `{"request_id":"req_1","expires_at":"next tuesday"}`})

	got, err := bareService().requestSend(context.Background(), "user@example.com")
	if err != nil {
		t.Fatalf("requestSend: %v", err)
	}
	if !got.expiresAt.IsZero() {
		t.Fatalf("expiry came back as %v, want the zero time so the placeholder stands", got.expiresAt)
	}
}

// A provider that cannot be reached at all is the same class of failure as one
// that answers 502: retryable, and never silently a success.
func TestAnUnreachableProviderIsUpstream(t *testing.T) {
	t.Setenv("EMAIL_VERIFY_API_KEY", "evk_test")
	// Reserved for documentation use and therefore not routable.
	t.Setenv("EMAIL_VERIFY_BASE_URL", "http://192.0.2.1:9")
	svc := &Service{http: &http.Client{Timeout: 250 * time.Millisecond}}

	if _, err := svc.requestSend(context.Background(), "user@example.com"); !errors.Is(err, ErrUpstream) {
		t.Fatalf("got %v, want ErrUpstream", err)
	}
}

// Health carries the key too: the stub refuses anything else with 401.
func TestHealthReportsWhatTheProviderSaid(t *testing.T) {
	stub := newStubProvider(t)
	svc := bareService()
	if err := svc.Health(context.Background()); err != nil {
		t.Fatalf("a healthy provider reported %v", err)
	}

	t.Setenv("EMAIL_VERIFY_API_KEY", "evk_wrong")
	if err := svc.Health(context.Background()); !errors.Is(err, ErrUpstream) {
		t.Fatalf("a health check without the right key reported %v, want ErrUpstream", err)
	}
	t.Setenv("EMAIL_VERIFY_API_KEY", "evk_test")

	stub.server.Close()
	if err := svc.Health(context.Background()); !errors.Is(err, ErrUpstream) {
		t.Fatalf("a provider that is down reported %v, want ErrUpstream", err)
	}
}

// A code that is not 4–8 digits is refused before anything is spent: no
// attempt is taken from the row and the provider is not asked. The service
// here has no store at all, so reaching it would panic.
func TestACodeOfTheWrongShapeIsRefusedBeforeAnythingIsSpent(t *testing.T) {
	stub := newStubProvider(t)
	svc := bareService()
	for _, code := range []string{"", "   ", "123", "123456789", "12a456", "12 345", "１２３４５６", "-12345"} {
		if _, err := svc.Check(context.Background(), "00000000-0000-0000-0000-000000000000", code); !errors.Is(err, ErrWrongCode) {
			t.Errorf("Check(%q) = %v, want ErrWrongCode", code, err)
		}
	}
	if calls, _ := stub.seen("/check"); calls != 0 {
		t.Fatalf("the provider was asked %d times about codes that could not be right", calls)
	}
}

// Retry-After has to be a number the caller can obey. Zero, or a negative
// duration from a window that has already passed, is an instruction to retry
// immediately — which is what the limit exists to prevent.
func TestRetryAfterIsAlwaysWorthWaiting(t *testing.T) {
	if got := retryAfter(nil); got < time.Minute {
		t.Errorf("retryAfter(nil) = %v, want at least a minute", got)
	}
	longPast := time.Now().Add(-3 * time.Hour)
	if got := retryAfter(&longPast); got < time.Minute {
		t.Errorf("retryAfter(long past) = %v, want at least a minute", got)
	}
	justNow := time.Now()
	if got := retryAfter(&justNow); got < 50*time.Minute || got > time.Hour {
		t.Errorf("retryAfter(now) = %v, want close to the full hour", got)
	}
}
