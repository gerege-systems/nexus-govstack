/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	manifest "github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// fetched is what one conditional GET of the catalogue came back with.
type fetched struct {
	body    []byte
	etag    string
	changed bool
}

// Refresh asks the registry for a catalogue newer than the one held.
//
// The second return value is false when the registry answered 304, which is the
// common case and the reason the ETag is kept: a sync that changes nothing must
// not churn the database or drop every workspace's app-gate cache.
func (p *Provider) Refresh(ctx context.Context) ([]manifest.CatalogApp, bool, error) {
	if !p.Remote() {
		return nil, false, ErrNoRegistry
	}

	// Before the first fetch of this process, so a registry answer replayed at
	// boot is held against the last one accepted before the restart.
	p.floorOnce.Do(p.seedFloorFromCache)

	p.mu.RLock()
	etag := p.etag
	p.mu.RUnlock()

	answer, err := telemetry.ObserveExternalValue(ctx, telemetry.SystemRegistry, "catalog",
		func(ctx context.Context) (fetched, error) {
			body, newETag, changed, err := p.fetch(ctx, etag)
			return fetched{body: body, etag: newETag, changed: changed}, err
		})
	if err != nil || !answer.changed {
		return nil, false, err
	}
	body, newETag := answer.body, answer.etag

	apps, generatedAt, err := p.parseSigned(body)
	if err != nil {
		return nil, false, err
	}
	// Equal is accepted: a restart forgets the ETag, and the registry then
	// sends the very document already held, which is not a rollback. The ETag
	// is not advanced on a refusal, so the next sync asks again rather than
	// being told 304 about a document this instance never took.
	p.mu.Lock()
	floor := p.newest
	if generatedAt.Before(floor) {
		p.mu.Unlock()
		slog.Warn("catalog: refused a registry catalogue older than the one already accepted; keeping the current one",
			"url", p.cfg.URL, "generated_at", generatedAt, "accepted", floor)
		return nil, false, fmt.Errorf("%w (generated_at %s, accepted %s)", ErrStaleCatalog,
			generatedAt.Format(time.RFC3339), floor.Format(time.RFC3339))
	}
	p.newest = generatedAt
	p.mu.Unlock()

	// Cached after acceptance, not before: the cache is the last catalogue this
	// instance was willing to run, so writing a document that failed
	// verification would poison the fallback it exists to be.
	if err := p.writeCache(body); err != nil {
		slog.Warn("catalog: could not write the disk cache; a restart will fall back to the bundled file",
			"path", p.cfg.CachePath, "error", err)
	}

	p.mu.Lock()
	p.etag = newETag
	p.mu.Unlock()
	return p.remember(apps), true, nil
}

// fetch performs one conditional GET. changed is false on 304.
func (p *Provider) fetch(ctx context.Context, etag string) (body []byte, newETag string, changed bool, err error) {
	target := fmt.Sprintf("%s/catalog?platform=%s&channel=%s",
		p.cfg.URL, urlValue(p.cfg.PlatformVersion), urlValue(p.cfg.Channel))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Accept", "application/json")
	// Who is asking. Never logged and never written to the cache file: the
	// cache holds the answer, and an answer is not a credential.
	if p.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+p.cfg.Token)
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	res, err := p.client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer func() { _ = res.Body.Close() }()

	switch res.StatusCode {
	case http.StatusNotModified:
		return nil, etag, false, nil
	case http.StatusOK:
	default:
		return nil, "", false, &StatusError{Code: res.StatusCode, Status: res.Status}
	}

	body, err = io.ReadAll(io.LimitReader(res.Body, maxCatalogBytes+1))
	if err != nil {
		return nil, "", false, err
	}
	if len(body) > maxCatalogBytes {
		return nil, "", false, fmt.Errorf("registry catalog exceeds %d bytes", maxCatalogBytes)
	}
	return body, res.Header.Get("ETag"), true, nil
}
