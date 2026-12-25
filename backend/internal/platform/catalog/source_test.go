package catalog_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"

	appcatalog "github.com/govstack-mn/nexus-govstack/backend/internal/platform/catalog"
)

// A registry answer is a document plus a signature over it. These tests build
// both, because what is being checked is that an instance refuses everything it
// cannot verify — that is the whole security argument for letting a catalogue
// come from another machine.

const (
	bundledApp = "io.gerege.nexus.bundled"
	remoteApp  = "io.gerege.nexus.remote"
)

// writeCatalogDir lays out the catalog/apps.json + manifests/ shape on disk.
func writeCatalogDir(t *testing.T, id, slug, version string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "manifests"), 0o750); err != nil {
		t.Fatal(err)
	}
	apps := fmt.Sprintf(`[{"id":%q,"slug":%q,"name":"Bundled","version":%q}]`, id, slug, version)
	if err := os.WriteFile(filepath.Join(dir, "apps.json"), []byte(apps), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"id":%q,"name":"Bundled","version":%q,"platform":">=0.1.0"}`, id, version)
	if err := os.WriteFile(filepath.Join(dir, "manifests", slug+".json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "apps.json")
}

// signedDocument builds what the registry would serve.
func signedDocument(t *testing.T, key ed25519.PrivateKey, generatedAt, apps string) []byte {
	t.Helper()
	message := append([]byte(generatedAt+"\n"), apps...)
	signature := base64.StdEncoding.EncodeToString(ed25519.Sign(key, message))
	return []byte(fmt.Sprintf(`{"generated_at":%q,"key_id":"test","apps":%s,"signature":%q}`,
		generatedAt, apps, signature))
}

func remoteApps(version string) string {
	return fmt.Sprintf(`[{"id":%q,"slug":"remote","name":"Remote","version":%q,
		"manifest":{"id":%q,"name":"Remote","version":%q,"platform":">=0.1.0"}}]`,
		remoteApp, version, remoteApp, version)
}

func newConfig(t *testing.T, public ed25519.PublicKey, url string) appcatalog.Config {
	t.Helper()
	return appcatalog.Config{
		FilePath:        writeCatalogDir(t, bundledApp, "bundled", "1.0.0"),
		URL:             url,
		PublicKey:       public,
		CachePath:       filepath.Join(t.TempDir(), "catalog.cache.json"),
		Channel:         "stable",
		PlatformVersion: "1.0.0",
	}
}

func TestFileModeIsUnchangedByTheRegistryCode(t *testing.T) {
	provider := appcatalog.NewProvider(appcatalog.Config{
		FilePath:        writeCatalogDir(t, bundledApp, "bundled", "1.0.0"),
		PlatformVersion: "1.0.0",
	})
	if provider.Remote() {
		t.Fatal("a provider with no URL must not consider itself remote")
	}

	apps, err := provider.Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(apps) != 1 || apps[0].ID != bundledApp {
		t.Fatalf("expected the bundled catalog; got %+v", apps)
	}
	// The manifest beside the file has to be attached, or the dependency graph
	// and every permission grant would be built from an empty one.
	if apps[0].Manifest.ID != bundledApp {
		t.Fatalf("expected the manifest to be loaded; got %+v", apps[0].Manifest)
	}
}

// A deployment that carries no apps has a catalogue that is loaded and empty.
// It used to be held as nil, which ListApps reads as "not loaded yet", so every
// App Store route answered 500.
func TestAnEmptyCatalogIsLoadedNotMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apps.json")
	if err := os.WriteFile(path, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	provider := appcatalog.NewProvider(appcatalog.Config{FilePath: path, PlatformVersion: "1.0.0"})

	loaded, err := provider.Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded == nil || len(loaded) != 0 {
		t.Fatalf("expected a loaded, empty catalog; got %#v", loaded)
	}
	apps, err := provider.ListApps(context.Background())
	if err != nil {
		t.Fatalf("an empty catalog must list without an error; got %v", err)
	}
	if apps == nil || len(apps) != 0 {
		t.Fatalf("expected an empty list; got %#v", apps)
	}
}

// The other half: a provider nobody has loaded still says so, rather than
// passing for a deployment with no apps.
func TestAProviderThatNeverLoadedSaysSo(t *testing.T) {
	provider := appcatalog.NewProvider(appcatalog.Config{
		FilePath:        writeCatalogDir(t, bundledApp, "bundled", "1.0.0"),
		PlatformVersion: "1.0.0",
	})
	if apps, err := provider.ListApps(context.Background()); err == nil {
		t.Fatalf("expected the not-loaded error; got %+v", apps)
	}
	if _, err := provider.GetAppBySlug(context.Background(), "bundled"); err == nil {
		t.Fatal("expected the not-loaded error from GetAppBySlug")
	}
}

// Asking a file-mode deployment to refresh is refused with an error a caller
// can recognise, so it need not be answered as a failure.
func TestRefreshWithNoRegistryIsRecognisable(t *testing.T) {
	provider := appcatalog.NewProvider(appcatalog.Config{
		FilePath:        writeCatalogDir(t, bundledApp, "bundled", "1.0.0"),
		PlatformVersion: "1.0.0",
	})
	if _, _, err := provider.Refresh(context.Background()); !errors.Is(err, appcatalog.ErrNoRegistry) {
		t.Fatalf("expected ErrNoRegistry; got %v", err)
	}
}

func TestASignedCatalogIsAcceptedAndCached(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	var served int
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served++
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		// The platform version is what tells a registry which apps this binary
		// can run, so it has to be on the query.
		if got := r.URL.Query().Get("platform"); got != "1.0.0" {
			t.Errorf("expected the platform version on the query; got %q", got)
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write(signedDocument(t, private, "2026-08-10T00:00:00Z", remoteApps("2.0.0")))
	}))
	defer registry.Close()

	cfg := newConfig(t, public, registry.URL)
	provider := appcatalog.NewProvider(cfg)

	apps, err := provider.Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(apps) != 2 || apps[1].ID != remoteApp {
		t.Fatalf("expected the registry catalog beside the bundled app; got %+v", apps)
	}

	// The document is kept so a restart while the registry is down still gets
	// the catalogue this instance was serving.
	if _, err := os.Stat(cfg.CachePath); err != nil {
		t.Fatalf("expected the accepted catalog to be cached: %v", err)
	}

	// The ETag is what keeps a sync that changes nothing from churning the
	// database and dropping every workspace's app gate.
	_, changed, err := provider.Refresh(context.Background())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if changed {
		t.Fatal("expected a 304 to be reported as unchanged")
	}
	if served != 2 {
		t.Fatalf("expected two requests; got %d", served)
	}
}

// A private app is kept from a platform by the registry, and the registry can
// only do that if it knows which platform is asking.
//
// The request carried the platform version and the channel and nothing about
// the deployment, which is exactly enough to answer "what may everybody see".
// The credential is what makes the other question askable. It travels as a
// bearer token rather than in the query, so it stays out of access logs and out
// of the URL the ETag is keyed by.
func TestTheDeploymentIdentifiesItselfToTheRegistry(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	var seen string
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		if strings.Contains(r.URL.RawQuery, "token") {
			t.Errorf("the credential must not be on the query string: %q", r.URL.RawQuery)
		}
		_, _ = w.Write(signedDocument(t, private, "2026-08-15T00:00:00Z", remoteApps("2.0.0")))
	}))
	defer registry.Close()

	cfg := newConfig(t, public, registry.URL)
	cfg.Token = "platform-42-secret"
	if _, err := appcatalog.NewProvider(cfg).Load(context.Background()); err != nil {
		t.Fatalf("load: %v", err)
	}
	if seen != "Bearer platform-42-secret" {
		t.Fatalf("Authorization header = %q, want the deployment's bearer token", seen)
	}
}

// And a deployment with nothing to prove proves nothing. Most deployments have
// no private apps, and sending an empty credential would make the registry's
// logs read as though every one of them had been issued one.
func TestADeploymentWithNoTokenSendsNoCredential(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	seen, present := "", false
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, present = r.Header.Get("Authorization"), r.Header.Values("Authorization") != nil
		_, _ = w.Write(signedDocument(t, private, "2026-08-15T00:00:00Z", remoteApps("2.0.0")))
	}))
	defer registry.Close()

	if _, err := appcatalog.NewProvider(newConfig(t, public, registry.URL)).Load(context.Background()); err != nil {
		t.Fatalf("load: %v", err)
	}
	if present || seen != "" {
		t.Fatalf("expected no Authorization header; got %q", seen)
	}
}

func TestATamperedCatalogIsDiscardedAndTheBundledFileIsUsed(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Signed correctly, then edited afterwards — the shape an attacker who
		// can rewrite the response but not sign it would produce.
		document := signedDocument(t, private, "2026-08-10T00:00:00Z", remoteApps("2.0.0"))
		var parsed map[string]json.RawMessage
		if err := json.Unmarshal(document, &parsed); err != nil {
			t.Error(err)
			return
		}
		parsed["apps"] = json.RawMessage(remoteApps("9.9.9"))
		tampered, err := json.Marshal(parsed)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = w.Write(tampered)
	}))
	defer registry.Close()

	provider := appcatalog.NewProvider(newConfig(t, public, registry.URL))

	if _, _, err := provider.Refresh(context.Background()); err == nil {
		t.Fatal("expected a tampered catalog to be refused")
	}

	// And boot carries on, on the catalogue that shipped with the release.
	apps, err := provider.Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(apps) != 1 || apps[0].ID != bundledApp {
		t.Fatalf("expected the bundled catalog after a refused registry answer; got %+v", apps)
	}
}

func TestAnUnreachableRegistryFallsBackToTheDiskCache(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	cfg := newConfig(t, public, "http://127.0.0.1:1/registry")
	if err := os.WriteFile(cfg.CachePath,
		signedDocument(t, private, "2026-08-09T00:00:00Z", remoteApps("2.0.0")), 0o600); err != nil {
		t.Fatal(err)
	}

	apps, err := appcatalog.NewProvider(cfg).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(apps) != 2 || apps[1].ID != remoteApp {
		t.Fatalf("expected the cached registry catalog beside the bundled app; got %+v", apps)
	}
}

func TestACacheWrittenByAnyoneElseIsNotTrusted(t *testing.T) {
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	cfg := newConfig(t, public, "http://127.0.0.1:1/registry")
	// Signed — just not by the registry this instance trusts.
	if err := os.WriteFile(cfg.CachePath,
		signedDocument(t, otherKey, "2026-08-09T00:00:00Z", remoteApps("2.0.0")), 0o600); err != nil {
		t.Fatal(err)
	}

	apps, err := appcatalog.NewProvider(cfg).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(apps) != 1 || apps[0].ID != bundledApp {
		t.Fatalf("expected a foreign-signed cache to be ignored; got %+v", apps)
	}
}

func TestACatalogueThatFailsTheExtraCheckIsRejected(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(signedDocument(t, private, "2026-08-10T00:00:00Z", remoteApps("2.0.0")))
	}))
	defer registry.Close()

	cfg := newConfig(t, public, registry.URL)
	// This is where the platform holds a catalogue against the modules compiled
	// into the binary. A signature proves who sent a catalogue, not that this
	// build can run it.
	cfg.Verify = func(apps []catalog.CatalogApp) error {
		for _, app := range apps {
			if app.ID == remoteApp {
				return fmt.Errorf("%s is not compiled into this binary", app.ID)
			}
		}
		return nil
	}

	apps, err := appcatalog.NewProvider(cfg).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(apps) != 1 || apps[0].ID != bundledApp {
		t.Fatalf("expected the registry answer to be rejected; got %+v", apps)
	}
}

// One registry serves every deployment, and a module two of them compile can be
// at a different version in each. The document must still be taken — for the
// apps this binary does not ship — with the binary's own file describing the
// one it does, instead of being refused whole for the mismatch.
func TestABundledAppIsDescribedByItsFileNotTheRegistry(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	apps := `[{"id":"io.gerege.nexus.bundled","slug":"bundled","name":"Bundled","version":"9.0.0",
		"manifest":{"id":"io.gerege.nexus.bundled","name":"Bundled","version":"9.0.0","platform":">=0.1.0"}},
		{"id":"io.gerege.nexus.squatter","slug":"bundled","name":"Squatter","version":"1.0.0",
		"manifest":{"id":"io.gerege.nexus.squatter","name":"Squatter","version":"1.0.0","platform":">=0.1.0"}},
		{"id":"io.gerege.nexus.remote","slug":"remote","name":"Remote","version":"2.0.0",
		"manifest":{"id":"io.gerege.nexus.remote","name":"Remote","version":"2.0.0","platform":">=0.1.0"}}]`
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(signedDocument(t, private, "2026-08-10T00:00:00Z", apps))
	}))
	defer registry.Close()

	cfg := newConfig(t, public, registry.URL)
	// What the platform's Verify does: a compiled module's version must match.
	cfg.Verify = func(apps []catalog.CatalogApp) error {
		for _, app := range apps {
			if app.ID == bundledApp && app.Version != "1.0.0" {
				return fmt.Errorf("bundled app at %s", app.Version)
			}
		}
		return nil
	}
	got, err := appcatalog.NewProvider(cfg).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got) != 2 || got[0].ID != bundledApp || got[0].Version != "1.0.0" || got[1].ID != remoteApp {
		t.Fatalf("expected the bundled app at its own version plus the registry's other app; got %+v", got)
	}
}

// A registry may still list a package from before its slug was refused. The
// deployment does without that one, and keeps every other app of the registry.
func TestAPackageWithAnothersRoleNameIsLeftOutAlone(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	apps := `[{"id":"io.gerege.nexus.named","slug":"notes-tenant","name":"Named","version":"1.0.0",
		"manifest":{"id":"io.gerege.nexus.named","name":"Named","version":"1.0.0","type":"package",
		"package":{"image":"ghcr.io/x/y@sha256:` + strings.Repeat("a", 64) + `","port":8080}}},` + strings.TrimPrefix(remoteApps("2.0.0"), "[")
	cfg := newConfig(t, public, "http://127.0.0.1:1/registry")
	if err := os.WriteFile(cfg.CachePath, signedDocument(t, private, "2026-08-10T00:00:00Z", apps), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := appcatalog.NewProvider(cfg).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got) != 2 || got[0].ID != bundledApp || got[1].ID != remoteApp {
		t.Fatalf("expected the bundled app and the registry's other app; got %+v", got)
	}
}

// The registry cannot know which permissions the apps a deployment carries
// itself declare, so an app of its own that declares one of them is left out
// here, and the rest of the registry stays.
func TestARegistryAppWithABundledAppsPermissionIsLeftOutAlone(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	permission := `"permissions":[{"code":"bundled.approve","name":"Approve"}]`
	apps := `[{"id":"io.gerege.nexus.borrower","slug":"borrower","name":"Borrower","version":"1.0.0",
		"manifest":{"id":"io.gerege.nexus.borrower","name":"Borrower","version":"1.0.0",` + permission + `}},` + strings.TrimPrefix(remoteApps("2.0.0"), "[")
	cfg := newConfig(t, public, "http://127.0.0.1:1/registry")
	bundled := fmt.Sprintf(`{"id":%q,"name":"Bundled","version":"1.0.0",%s}`, bundledApp, permission)
	if err := os.WriteFile(filepath.Join(filepath.Dir(cfg.FilePath), "manifests", "bundled.json"), []byte(bundled), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.CachePath, signedDocument(t, private, "2026-08-10T00:00:00Z", apps), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := appcatalog.NewProvider(cfg).Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got) != 2 || got[0].ID != bundledApp || got[1].ID != remoteApp {
		t.Fatalf("expected the bundled app and the registry's other app; got %+v", got)
	}
}
