package catalog_test

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	appcatalog "github.com/gerege-systems/nexus-govstack/backend/internal/platform/catalog"
)

// A signature says the registry wrote a document, not that it still means it.
// Once a newer catalogue is accepted, an older one — however validly signed —
// is refused and the current one is kept.
func TestAnOlderSignedCatalogIsRefusedAfterANewerOne(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("ETag", `"new"`)
			_, _ = w.Write(signedDocument(t, private, "2026-08-10T00:00:00Z", remoteApps("2.0.0")))
			return
		}
		w.Header().Set("ETag", `"old"`)
		_, _ = w.Write(signedDocument(t, private, "2026-08-01T00:00:00Z", remoteApps("1.0.0")))
	}))
	defer registry.Close()

	provider := appcatalog.NewProvider(newConfig(t, public, registry.URL))
	if _, err := provider.Load(context.Background()); err != nil {
		t.Fatalf("load: %v", err)
	}

	apps, changed, err := provider.Refresh(context.Background())
	if !errors.Is(err, appcatalog.ErrStaleCatalog) || changed || apps != nil {
		t.Fatalf("an older catalogue was not refused: apps=%v changed=%v err=%v", apps, changed, err)
	}
	held, err := provider.ListApps(context.Background())
	if err != nil || len(held) != 2 || held[1].Version != "2.0.0" {
		t.Fatalf("the newer catalogue was not kept: %+v %v", held, err)
	}
}

// The same replay at boot: the cache holds the last document accepted before the
// restart, and the registry (or whatever answers for it) serves an older one.
func TestAReplayAtBootDoesNotRollBackPastTheCache(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(signedDocument(t, private, "2026-08-01T00:00:00Z", remoteApps("1.0.0")))
	}))
	defer registry.Close()

	cfg := newConfig(t, public, registry.URL)
	if err := os.WriteFile(cfg.CachePath,
		signedDocument(t, private, "2026-08-10T00:00:00Z", remoteApps("2.0.0")), 0o600); err != nil {
		t.Fatal(err)
	}

	apps, err := appcatalog.NewProvider(cfg).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(apps) != 2 || apps[1].Version != "2.0.0" {
		t.Fatalf("the replayed older catalogue was served over the newer cache: %+v", apps)
	}
}

// Re-fetching the document already held — what a restart does, having lost the
// ETag — is not a rollback.
func TestTheSameCatalogueIsAcceptedAgain(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	document := signedDocument(t, private, "2026-08-10T00:00:00Z", remoteApps("2.0.0"))
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(document)
	}))
	defer registry.Close()

	cfg := newConfig(t, public, registry.URL)
	if err := os.WriteFile(cfg.CachePath, document, 0o600); err != nil {
		t.Fatal(err)
	}
	provider := appcatalog.NewProvider(cfg)
	if _, err := provider.Load(context.Background()); err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, changed, err := provider.Refresh(context.Background()); err != nil || !changed {
		t.Fatalf("the same document was refused: changed=%v err=%v", changed, err)
	}
}

// generated_at is only useful if it can be ordered.
func TestACatalogueWithAnUnreadableGeneratedAtIsRefused(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(signedDocument(t, private, "last tuesday", remoteApps("2.0.0")))
	}))
	defer registry.Close()

	if _, _, err := appcatalog.NewProvider(newConfig(t, public, registry.URL)).Refresh(context.Background()); err == nil {
		t.Fatal("a catalogue whose age cannot be compared was accepted")
	}
}
