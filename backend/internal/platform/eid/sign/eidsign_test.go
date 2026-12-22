package sign

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/netguard"
)

// memoryCache is the session store a test needs: the platform's own is Postgres.
type memoryCache struct {
	mu     sync.Mutex
	values map[string]string
	ttls   map[string]time.Duration
}

func newMemoryCache() *memoryCache {
	return &memoryCache{values: map[string]string{}, ttls: map[string]time.Duration{}}
}

func (c *memoryCache) Set(_ context.Context, key string, value any, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.values[key] = value.(string)
	c.ttls[key] = ttl
	return nil
}

func (c *memoryCache) ttl(key string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ttls[key]
}

func (c *memoryCache) Get(_ context.Context, key string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	value, ok := c.values[key]
	if !ok {
		return "", errors.New("not found")
	}
	return value, nil
}

func newTestUsecase(t *testing.T, handler http.HandlerFunc) (*usecase, *memoryCache) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	store := newMemoryCache()
	built, err := NewUsecase(store, Config{BaseURL: server.URL, RPUUID: "rp", RPName: "Gerege Nexus", APISecret: "rp_sk"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	u := built.(*usecase)
	// Background work runs at once, so a test sees what it did.
	u.later = func(f func()) { f() }
	return u, store
}

// A citizen who is not registered as able to act for an organisation gets a
// refusal that says so. Hiding it behind a 500 sends them to support.
func TestSigningForAnWorkspaceYouCannotRepresentIsRefused(t *testing.T) {
	ca := newSigningCA(t)
	ca.reps = []map[string]any{{"orgEtsi": "NTRMN-7654321", "claimedRole": "Захирал, Өөр ХХК (NTRMN-7654321)"}}
	u, _ := newTestUsecase(t, ca.handler("OK"))
	_, err := u.Init(context.Background(), "ТТ90010111", "Иргэн", "гэрээ.pdf",
		[]byte("%PDF-1.7 гэрээ"), "NTRMN-1234567", "", "", PDFLook{})
	if !errors.Is(err, ErrNotRepresentative) {
		t.Fatalf("error is %v, want ErrNotRepresentative", err)
	}
	if ca.certChoices != 0 {
		t.Errorf("the phone was asked for a certificate %d times before the refusal", ca.certChoices)
	}
}

// Somebody else's ceremony is answered exactly as an unknown one, so that a
// session id cannot be probed for existence — and so that a transfer cannot be
// signed with another citizen's approval.
func TestAnotherCitizensSessionIsNotFound(t *testing.T) {
	ca := newSigningCA(t)
	u, _ := newTestUsecase(t, ca.handler("OK"))
	u.cfg.Trust = ca.trust
	ctx := context.Background()

	started, err := u.InitDigest(ctx, "ТТ90010111", "Иргэн", hex.EncodeToString(make([]byte, 32)), "Шилжүүлэг", "", "")
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}

	for name, call := range map[string]func() error{
		"poll":     func() error { _, err := u.Poll(ctx, "АА00112233", started.SessionID); return err },
		"verify":   func() error { _, err := u.VerifiedDigest(ctx, "АА00112233", started.SessionID); return err },
		"download": func() error { _, err := u.Download(ctx, "АА00112233", started.SessionID); return err },
	} {
		if err := call(); !errors.Is(err, ErrSessionNotFound) {
			t.Errorf("%s answered %v, want ErrSessionNotFound", name, err)
		}
	}

	// And the owner does reach it.
	if state, err := u.Poll(ctx, "ТТ90010111", started.SessionID); err != nil || state != "completed" {
		t.Fatalf("the owner got %q, %v", state, err)
	}
}

func TestTheCeremonysOutcomeIsReadFromTheEndResult(t *testing.T) {
	for endResult, want := range map[string]string{
		"OK":                               "completed",
		"USER_REFUSED":                     "rejected",
		"USER_REFUSED_DISPLAYTEXTANDPIN":   "rejected",
		"USER_REFUSED_CONFIRMATIONMESSAGE": "rejected",
		"TIMEOUT":                          "expired",
		"WRONG_VC":                         "failed",
	} {
		ca := newSigningCA(t)
		u, _ := newTestUsecase(t, ca.handler(endResult))
		u.cfg.Trust = ca.trust
		ctx := context.Background()
		started, err := u.InitDigest(ctx, "ТТ90010111", "Иргэн", hex.EncodeToString(make([]byte, 32)), "Шилжүүлэг", "", "")
		if err != nil {
			t.Fatalf("%s: initiate: %v", endResult, err)
		}
		state, err := u.Poll(ctx, "ТТ90010111", started.SessionID)
		if err != nil {
			t.Fatalf("%s: poll: %v", endResult, err)
		}
		if state != want {
			t.Errorf("endResult %s became %q, want %q", endResult, state, want)
		}
	}
}

func TestOnlyASHA256DigestIsSigned(t *testing.T) {
	u, _ := newTestUsecase(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a malformed digest reached e-ID")
	})
	for _, bad := range []string{"", "not-hex", hex.EncodeToString(make([]byte, 20))} {
		if _, err := u.InitDigest(context.Background(), "ТТ90010111", "Иргэн", bad, "Шилжүүлэг", "", ""); !errors.Is(err, ErrBadDigest) {
			t.Errorf("digest %q answered %v, want ErrBadDigest", bad, err)
		}
	}
}

// The text is Cyrillic and the field is sixty *characters*. Cutting at sixty
// bytes lands mid-letter, and the e-ID app refuses what it cannot decode.
func TestTheApprovalTextIsCutByCharactersNotBytes(t *testing.T) {
	long := strings.Repeat("ш", 100)
	got := []rune(clampDisplayText(long))
	if len(got) != 60 {
		t.Fatalf("kept %d characters, want 60", len(got))
	}
	if clampDisplayText("  ") == "" {
		t.Error("an empty text should fall back to something the citizen can read")
	}
}

// A client that sends a whole path as the file name must not put it on the
// public verification page.
func TestTheFileNameIsStrippedOfItsPath(t *testing.T) {
	if got := clampFileName(`C:\Users\bat\Documents\гэрээ.pdf`); got != "гэрээ.pdf" {
		t.Errorf("clampFileName = %q", got)
	}
	if got := clampFileName("/tmp/гэрээ.pdf"); got != "гэрээ.pdf" {
		t.Errorf("clampFileName = %q", got)
	}
	if got := clampFileName("гэ\x00рээ\t.pdf"); got != "гэрээ.pdf" {
		t.Errorf("control characters survived: %q", got)
	}
	if got := []rune(clampFileName(strings.Repeat("а", 200) + ".pdf")); len(got) != maxFileNameRunes {
		t.Errorf("kept %d characters, want %d", len(got), maxFileNameRunes)
	}
}

// The signature and stamp images come from URLs a user typed. Fetching one must
// not become a way to read this deployment's own network.
//
// The guard is the platform's own (netguard, whose test names every range);
// what is checked here is that this client is built on it: a server listening
// inside the deployment is never connected to.
func TestUserSuppliedImageURLsCannotReachTheInternalNetwork(t *testing.T) {
	t.Setenv(netguard.AllowPrivateEnv, "")
	u, _ := newTestUsecase(t, func(http.ResponseWriter, *http.Request) {
		t.Error("a non-https image URL was fetched")
	})
	refusedByTheGuard(t, u.assetClient)

	// And a scheme other than https is refused before the client is asked.
	for _, bad := range []string{"http://example.mn/stamp.png", "file:///etc/passwd", "not a url"} {
		if image := u.fetchAssetImage(context.Background(), bad); image != nil {
			t.Errorf("%q returned an image", bad)
		}
	}
}

// A document can only be downloaded once the citizen has actually approved it.
func TestADocumentIsNotDownloadableBeforeItIsSigned(t *testing.T) {
	u, _ := newTestUsecase(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/signature/notification/") {
			_, _ = w.Write([]byte(`{"sessionID":"eid-1","vc":{"value":"4722"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"state":"RUNNING"}`))
	})
	ctx := context.Background()
	started, err := u.InitDigest(ctx, "ТТ90010111", "Иргэн", hex.EncodeToString(make([]byte, 32)), "Шилжүүлэг", "", "")
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if _, err := u.Download(ctx, "ТТ90010111", started.SessionID); !errors.Is(err, ErrNotCompleted) {
		t.Fatalf("download answered %v, want ErrNotCompleted", err)
	}
	if _, err := u.VerifiedDigest(ctx, "ТТ90010111", started.SessionID); !errors.Is(err, ErrNotCompleted) {
		t.Fatalf("verify answered %v, want ErrNotCompleted", err)
	}
}

// refusedByTheGuard asks client for a server that listens on loopback, as
// anything reachable only from inside the deployment would, and fails the test
// unless the connection was refused before the request left.
func refusedByTheGuard(t *testing.T, client *http.Client) {
	t.Helper()
	reached := false
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(inside.Close)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, inside.URL, http.NoBody)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("the client connected to an address inside the deployment")
	}
	if reached {
		t.Fatal("the request arrived at a server inside the deployment")
	}
	if !strings.Contains(err.Error(), "refused to connect to") {
		t.Fatalf("the connection failed for another reason than the guard: %v", err)
	}
}
