/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	manifest "github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// seedFloorFromCache raises the replay floor to the cached document's
// generated_at. Only the signature is checked, not the apps: a cache this build
// will not serve (stale_cache_test.go) is still proof that the registry once
// published something that new, so anything older is still a rollback.
func (p *Provider) seedFloorFromCache() {
	if p.cfg.CachePath == "" {
		return
	}
	// #nosec G304 -- CATALOG_CACHE_PATH is deployment configuration; only a
	// timestamp under the registry's signature is taken from it.
	body, err := os.ReadFile(p.cfg.CachePath)
	if err != nil {
		return
	}
	_, generatedAt, err := p.verifySigned(body)
	if err != nil {
		return
	}
	p.mu.Lock()
	if generatedAt.After(p.newest) {
		p.newest = generatedAt
	}
	p.mu.Unlock()
}

// loadCache reads the last accepted document back, signature and all.
//
// It is verified again rather than trusted for having been verified once: the
// file sits on disk between two boots, and anything that could edit it could
// also have written it in the first place. It is also held against the replay
// floor, so a cache swapped for an older signed document is not served over a
// newer one accepted since.
func (p *Provider) loadCache() ([]manifest.CatalogApp, error) {
	// #nosec G304 -- CATALOG_CACHE_PATH is deployment configuration, and what
	// is read from it is only used if it carries the registry's signature.
	body, err := os.ReadFile(p.cfg.CachePath)
	if err != nil {
		return nil, err
	}
	apps, generatedAt, err := p.parseSigned(body)
	if err != nil {
		return nil, err
	}
	p.mu.RLock()
	floor := p.newest
	p.mu.RUnlock()
	if generatedAt.Before(floor) {
		return nil, fmt.Errorf("%w (cache generated_at %s, accepted %s)", ErrStaleCatalog,
			generatedAt.Format(time.RFC3339), floor.Format(time.RFC3339))
	}
	return apps, nil
}

func (p *Provider) writeCache(body []byte) error {
	if p.cfg.CachePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p.cfg.CachePath), 0o750); err != nil {
		return err
	}
	// Written beside and renamed: a half-written cache is a fallback that fails
	// exactly when the registry is already down, which is the one moment it has
	// a job to do.
	temp := p.cfg.CachePath + ".tmp"
	if err := os.WriteFile(temp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, p.cfg.CachePath)
}

// remember holds apps, joined to the deployment's local ones, and returns what it holds.
func (p *Provider) remember(apps []manifest.CatalogApp) []manifest.CatalogApp {
	apps = p.withLocal(apps)
	p.mu.Lock()
	p.current = apps
	p.mu.Unlock()
	return apps
}
