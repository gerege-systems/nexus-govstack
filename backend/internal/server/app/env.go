/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/apps"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/federation"
	appcatalog "github.com/gerege-systems/nexus-govstack/backend/internal/platform/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

// federatedSignInFromEnv is the SSO provider this deployment signs its people
// in through, or nil when it has none.
func federatedSignInFromEnv() (*federation.Client, error) {
	// The relying-party half. A deployment that names a provider but cannot
	// reach it is a deployment nobody can sign in to, so a configuration that
	// cannot work is a startup failure rather than a surprise at the first
	// sign-in — but the provider being *reachable* is not checked here, because
	// that is a running condition and not a configuration one.
	ssoClientConfig := federation.ConfigFromEnv()
	if err := ssoClientConfig.Validate(); err != nil {
		return nil, fmt.Errorf("SSO client configuration: %w", err)
	}
	var federatedSignIn *federation.Client
	if ssoClientConfig.Enabled() {
		federatedSignIn = federation.New(ssoClientConfig)
		slog.Info("this deployment signs people in through an SSO provider",
			"issuer", ssoClientConfig.Issuer,
			"client_id", ssoClientConfig.ClientID,
			"redirect_uri", ssoClientConfig.RedirectURI,
			"local_login", ssoClientConfig.LocalLogin)
	}
	return federatedSignIn, nil
}

// loadCatalogue loads the app catalogue and the installer that holds it, and
// keeps the apps table in step with it.
func loadCatalogue(db *pgxpool.Pool, catalogPath string) (*appcatalog.Provider, *apps.AppInstaller, error) {
	// Modules first, catalogue second: the catalogue is held against the module
	// registry as it is loaded, and Bootstrap is what fills that registry.
	catalogConfig := appcatalog.ConfigFromEnv(catalogPath, config.PlatformVersion)
	catalogConfig.Verify = apps.VerifyCatalogVersions
	catalogSource := appcatalog.NewProvider(catalogConfig)

	loadCtx, cancelLoad := context.WithTimeout(context.Background(), apps.CatalogLoadTimeout)
	defer cancelLoad()
	catalog, err := catalogSource.Load(loadCtx)
	if err != nil {
		return nil, nil, err
	}
	if catalogSource.Remote() {
		// Configured, not necessarily reached: Load says in its own log line
		// which source actually answered, and boot carries on either way.
		slog.Info("app catalog registry is configured",
			"apps", len(catalog), "sync_interval", catalogSource.SyncInterval().String())
	}

	installer := apps.NewAppInstaller(db, catalog, config.PlatformVersion)

	// Keep the apps table in step with the catalog file. A missing row makes
	// installation fail on the app_installations foreign key, so this is a
	// startup concern, not a seeding concern. A cold database must not stop the
	// process from booting — /ready reports that separately.
	syncCtx, cancelSync := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelSync()
	if err := installer.SyncCatalog(syncCtx); err != nil {
		slog.Error("failed to sync app catalog into database", "error", err)
	}
	return catalogSource, installer, nil
}
