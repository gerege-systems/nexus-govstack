/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"crypto/ed25519"
	"encoding/base64"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	manifest "github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// Where the catalogue comes from.
//
// The file is the source of truth for a self-hosted deployment and the last
// fallback for every other one, so it never stops being read: turning the
// registry on adds two sources in front of it rather than replacing it.
//
//	remote registry  → signed, fetched with an ETag, cached to disk
//	disk cache       → the last signed answer this instance accepted
//	bundled file     → catalog/apps.json, shipped with the release
//
// With APP_CATALOG_URL empty the first two do not exist and this package
// behaves exactly as it did when the file was all there was.
type Config struct {
	// FilePath is APP_CATALOG_PATH — the bundled catalogue. Manifests are read
	// from a "manifests" directory beside it.
	FilePath string

	// URL is APP_CATALOG_URL, the registry's base address. Empty means file
	// mode, which is the default and the only mode a self-hosted deployment
	// needs.
	URL string

	// PublicKey verifies the registry's signature. A remote catalogue is never
	// used without one: an unverifiable answer is discarded and the fallback
	// runs, because a registry that has been compromised or impersonated would
	// otherwise be able to hand every instance any manifest it liked.
	PublicKey ed25519.PublicKey

	// CachePath is where the last accepted signed document is kept, so a
	// restart while the registry is down still gets the catalogue it was
	// serving rather than the one the release shipped with.
	CachePath string

	// Channel is the publication channel asked for; "stable" unless set.
	Channel string

	// Token is APP_CATALOG_TOKEN — what this deployment is to the registry.
	//
	// Without it a catalogue request is anonymous, and an anonymous request can
	// only be answered with what every platform may see. That was the whole
	// answer until private apps existed: one catalogue, served to everyone,
	// verified by signature. A signature says who wrote a document; it says
	// nothing about who should be reading it, and the two are different
	// questions.
	//
	// So a deployment that has been granted a private app presents a credential
	// and the registry answers with the catalogue that deployment is entitled
	// to. The filtering happens there, not here: a platform cannot be trusted to
	// hide from itself what it has already been handed, and a document that
	// listed every private app for each reader to filter would have leaked
	// their names to everyone by the time anybody filtered anything.
	//
	// Empty is the normal case and stays the normal case. It is not a
	// degradation — a deployment with no private apps has nothing to prove.
	Token string

	// PlatformVersion is sent to the registry so it can answer with what this
	// binary can actually run, and is what manifests are validated against.
	PlatformVersion string

	// SyncInterval is how often the background refresh runs.
	SyncInterval time.Duration

	// Verify is an additional check a candidate catalogue must pass before it
	// is accepted. The platform uses it to hold the catalogue against the
	// modules compiled into this binary. A candidate that fails is discarded
	// and the next source is tried, so a bad publish costs an instance its
	// updates rather than its store.
	Verify func([]manifest.CatalogApp) error

	// HTTPClient is the client used for the registry. Nil gets a bounded
	// default; a test passes its own.
	HTTPClient *http.Client
}

// ConfigFromEnv reads the deployment's catalogue configuration.
//
// Every failure here — an unparseable key, a nonsense interval — leaves the
// instance in file mode with a warning rather than refusing to start. The
// registry is an optional source of updates; it is not what makes this platform
// able to serve the apps a workspace has already installed.
func ConfigFromEnv(filePath, platformVersion string) Config {
	cfg := Config{
		FilePath:        filePath,
		URL:             strings.TrimSuffix(strings.TrimSpace(os.Getenv("APP_CATALOG_URL")), "/"),
		CachePath:       strings.TrimSpace(os.Getenv("CATALOG_CACHE_PATH")),
		Channel:         strings.TrimSpace(os.Getenv("APP_CATALOG_CHANNEL")),
		Token:           strings.TrimSpace(os.Getenv("APP_CATALOG_TOKEN")),
		PlatformVersion: platformVersion,
		SyncInterval:    DefaultSyncInterval,
	}
	if cfg.CachePath == "" {
		cfg.CachePath = DefaultCachePath
	}
	if cfg.Channel == "" {
		cfg.Channel = defaultChannel
	}

	if raw := strings.TrimSpace(os.Getenv("CATALOG_SYNC_INTERVAL")); raw != "" {
		interval, err := time.ParseDuration(raw)
		switch {
		case err != nil:
			slog.Warn("catalog: CATALOG_SYNC_INTERVAL is not a duration; using the default",
				"value", raw, "default", DefaultSyncInterval)
		case interval < time.Minute:
			// A minute is already far more often than a catalogue changes.
			// Below that this is a load generator pointed at the registry.
			slog.Warn("catalog: CATALOG_SYNC_INTERVAL is below one minute; using one minute", "value", raw)
			cfg.SyncInterval = time.Minute
		default:
			cfg.SyncInterval = interval
		}
	}

	if cfg.URL == "" {
		return cfg
	}

	key := strings.TrimSpace(os.Getenv("APPSTORE_PUBLIC_KEY"))
	if key == "" {
		slog.Error("catalog: APP_CATALOG_URL is set but APPSTORE_PUBLIC_KEY is not; " +
			"an unsigned catalogue is never accepted, so this instance stays on its bundled catalog file")
		cfg.URL = ""
		return cfg
	}
	decoded, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		slog.Error("catalog: APPSTORE_PUBLIC_KEY is not a base64 Ed25519 public key; "+
			"this instance stays on its bundled catalog file", "length", len(decoded), "error", err)
		cfg.URL = ""
		return cfg
	}
	cfg.PublicKey = ed25519.PublicKey(decoded)
	return cfg
}

// urlValue keeps a configured value from changing the shape of the query.
func urlValue(value string) string {
	return strings.NewReplacer("&", "", "?", "", " ", "", "#", "").Replace(value)
}
