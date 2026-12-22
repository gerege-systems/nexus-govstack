/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * package-runner runs package apps beside the platform (docs/PACKAGES.md).
 * It is the only process with the Docker socket and the database owner's
 * credentials; the API never touches either.
 */
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/catalog"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	_ "github.com/gerege-systems/nexus-govstack/backend/internal/platform/outbound" // TLS 1.3 for the calls it makes
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/server/packagerunner"
	manifest "github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

func main() {
	if err := run(); err != nil {
		slog.Error("package-runner stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	secret := os.Getenv("PACKAGE_SECRET")
	if len(secret) < 32 {
		return errors.New("PACKAGE_SECRET must be at least 32 characters")
	}
	issuer := envOr("PACKAGE_ISSUER", os.Getenv("SSO_ISSUER"))
	network := os.Getenv("PACKAGE_NETWORK")
	if issuer == "" || network == "" || os.Getenv("DATABASE_URL") == "" {
		return errors.New("DATABASE_URL, PACKAGE_NETWORK and PACKAGE_ISSUER (or SSO_ISSUER) are required")
	}
	interval, err := time.ParseDuration(envOr("PACKAGE_RECONCILE_INTERVAL", "15s"))
	if err != nil {
		return err
	}
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()

	r := &packagerunner.Runner{
		DB: db,
		Engine: packagerunner.NewDocker(envOr("DOCKER_SOCKET", "/var/run/docker.sock"),
			os.Getenv("PACKAGE_REGISTRY_USER"), os.Getenv("PACKAGE_REGISTRY_TOKEN")),
		Network: network,
		Issuer:  issuer,
		JWKSURL: os.Getenv("PACKAGE_JWKS_URL"),
		Secret:  []byte(secret),
		DBHost:  os.Getenv("PACKAGE_DB_HOST"),
		// Comma separated image prefixes; the platform's own registry unless set.
		Registries: strings.Split(envOr("PACKAGE_REGISTRIES", "ghcr.io/gerege-systems/"), ","),
		Catalogue:  signedCatalogue(),
		// The apps.isolation setting, read on every pass (store below),
		// with APPS_ISOLATION in this process's environment as its fallback.
		Enforce: func() bool { return settings.Get(settings.AppsIsolation) == settings.IsolationEnforce },
	}
	// The platform settings an administrator writes (/admin): this process reads them
	// as the API does, from registry.platform_settings, before every pass.
	settingsStore := settings.NewStore(db)
	settings.UseStore(settingsStore)
	if r.Catalogue == nil {
		slog.Error("package-runner: no signed catalogue (APP_CATALOG_URL and APPSTORE_PUBLIC_KEY); " +
			"packages run as platform.packages describes them, unchecked")
	}
	slog.Info("package-runner started", "network", network, "interval", interval)
	for {
		if err := settingsStore.Load(ctx); err != nil {
			slog.Warn("package-runner: could not read the platform settings; using the last ones read", "error", err)
		}
		if err := r.Reconcile(ctx); err != nil {
			slog.Error("could not read the packages", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// signedCatalogue is the catalogue a row is held to, verified by this process
// rather than taken from platform.packages: the registry's document under
// APPSTORE_PUBLIC_KEY, read as the API reads it (with the bundled file when
// this image carries one), refreshed at most once a minute and only when a
// deploy asks. Nil when no registry is configured here.
func signedCatalogue() func(context.Context) ([]manifest.CatalogApp, error) {
	path := envOr("APP_CATALOG_PATH", "catalog/apps.json")
	if _, err := os.Stat(path); err != nil {
		path = ""
	}
	cfg := catalog.ConfigFromEnv(path, config.PlatformVersion)
	// The disk cache is the API's; this process holds its copy in memory.
	cfg.CachePath = ""
	provider := catalog.NewProvider(cfg)
	if !provider.Remote() {
		return nil
	}
	var refreshed time.Time
	return func(ctx context.Context) ([]manifest.CatalogApp, error) {
		if time.Since(refreshed) >= time.Minute {
			refreshed = time.Now()
			if _, _, err := provider.Refresh(ctx); err != nil {
				slog.Warn("package-runner: could not refresh the signed catalogue; holding packages to the last one verified", "error", err)
			}
		}
		return provider.ListApps(ctx)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
