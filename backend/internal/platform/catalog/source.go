/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	manifest "github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

const (
	// DefaultCachePath is where a packaged deployment can keep state.
	DefaultCachePath = "/var/lib/nexus/catalog.cache.json"
	// DefaultSyncInterval is deliberately unhurried: a catalogue change is a
	// publisher's act, and every instance polling harder buys nothing.
	DefaultSyncInterval = time.Hour
	// defaultChannel is what an instance follows unless it opts into another.
	defaultChannel = "stable"
	// maxCatalogBytes bounds what is read from the registry. The whole
	// catalogue with every manifest is tens of kilobytes; this is the ceiling
	// that keeps a hostile or broken endpoint from being an out-of-memory.
	maxCatalogBytes = 8 << 20
	// fetchTimeout bounds one attempt. Boot waits on the first one.
	fetchTimeout = 15 * time.Second
)

// Provider resolves the catalogue from whichever source can answer.
//
// It satisfies CatalogRepository, the boundary this package declared for a
// remote registry before there was one to talk to.
type Provider struct {
	cfg    Config
	client *http.Client

	mu      sync.RWMutex
	etag    string
	current []manifest.CatalogApp
	// newest is the highest generated_at this instance has accepted from the
	// registry, and the floor below which a signed document is refused. It is
	// seeded from the disk cache before the first fetch (see floorOnce), which
	// is how it survives a restart: the cache is the last document accepted, so
	// its generated_at is the watermark without a second file to keep in step.
	newest    time.Time
	floorOnce sync.Once
	// bundled is the bundled file's apps, read once: the local apps joined to
	// a registry's catalogue (local_apps.go).
	bundled     []manifest.CatalogApp
	bundledOnce sync.Once
}

// ErrStaleCatalog is a validly signed registry document older than one this
// instance has already accepted. The signature proves the registry wrote it;
// it does not prove the registry still means it — a captured document replayed
// by anything between the two is signed too, and would roll the store back to
// a catalogue with a version since withdrawn.
var ErrStaleCatalog = errors.New("registry catalog is older than the one already accepted")

// ErrNoRegistry is Refresh asked of a deployment that reads its catalogue from
// the bundled file. It is a way of running the platform, not a failure: a
// caller answers it as a refusal rather than as an error of its own.
var ErrNoRegistry = errors.New("no app catalog registry is configured")

// StatusError is the registry answering the catalogue request with a status
// other than 200 or 304. The code is safe to show an administrator.
type StatusError struct {
	Code   int
	Status string
}

func (e *StatusError) Error() string { return "registry answered " + e.Status }

// NewProvider builds a provider. It performs no I/O; Load does.
func NewProvider(cfg Config) *Provider {
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: fetchTimeout}
	}
	return &Provider{cfg: cfg, client: client}
}

// Remote reports whether a registry is configured and usable.
func (p *Provider) Remote() bool { return p.cfg.URL != "" && p.cfg.PublicKey != nil }

// SyncInterval is how often Refresh should be called.
func (p *Provider) SyncInterval() time.Duration { return p.cfg.SyncInterval }

// Load resolves the catalogue at boot, trying each source in turn.
//
// It fails only when the bundled file fails, which is the same startup error
// this platform has always had. A registry that is unreachable, slow, lying or
// gone costs a warning and nothing else — the same rule the cold-database path
// follows, and for the same reason: an instance that cannot boot serves nobody,
// including the workspaces whose apps are already installed and have not changed.
func (p *Provider) Load(ctx context.Context) ([]manifest.CatalogApp, error) {
	if p.Remote() {
		apps, _, err := p.Refresh(ctx)
		if err == nil && apps != nil {
			return apps, nil
		}
		if err != nil {
			slog.Warn("catalog: could not load from the registry; falling back",
				"url", p.cfg.URL, "error", err)
		}

		if cached, err := p.loadCache(); err != nil {
			// Absent on a first boot, which is not worth an error line.
			if !errors.Is(err, os.ErrNotExist) {
				slog.Warn("catalog: the disk cache could not be used; falling back to the bundled file",
					"path", p.cfg.CachePath, "error", err)
			}
		} else if err := p.check(cached); err != nil {
			// The cache is the only source that was accepted without being held
			// against the binary that is about to serve it, and it is the one
			// source that can be older than that binary: it was written by a
			// previous build, from a registry that has since moved on. A cache
			// naming apps this build no longer knows is worse than no cache —
			// the bundled file always matches the code.
			slog.Warn("catalog: the disk cache does not match this build; falling back to the bundled file",
				"path", p.cfg.CachePath, "error", err)
		} else {
			slog.Warn("catalog: serving the last catalogue accepted from the registry",
				"path", p.cfg.CachePath, "apps", len(cached))
			return p.remember(cached), nil
		}
	}

	apps, err := LoadFile(p.cfg.FilePath, p.cfg.PlatformVersion)
	if err != nil {
		return nil, err
	}
	if err := p.check(apps); err != nil {
		return nil, err
	}
	return p.remember(apps), nil
}

// check holds a candidate catalogue against the binary about to serve it.
func (p *Provider) check(apps []manifest.CatalogApp) error {
	if p.cfg.Verify == nil {
		return nil
	}
	return p.cfg.Verify(apps)
}

// ListApps returns the catalogue currently held. It does not fetch: the held
// copy is what the rest of the platform is serving, and a read path that could
// block on somebody else's HTTP server is not one.
func (p *Provider) ListApps(_ context.Context) ([]manifest.CatalogApp, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.current == nil {
		return nil, errors.New("the app catalog has not been loaded yet")
	}
	return p.current, nil
}

// GetAppBySlug returns one catalogue entry.
func (p *Provider) GetAppBySlug(ctx context.Context, slug string) (manifest.CatalogApp, error) {
	apps, err := p.ListApps(ctx)
	if err != nil {
		return manifest.CatalogApp{}, err
	}
	for _, app := range apps {
		if app.Slug == slug {
			return app, nil
		}
	}
	return manifest.CatalogApp{}, fmt.Errorf("app %q is not in the catalog", slug)
}
