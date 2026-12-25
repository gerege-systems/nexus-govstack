/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import "fmt"

// ValidateCatalog is what a catalogue has to satisfy whatever it arrived on.
//
// The file path validates each manifest as it reads it, so for that source this
// mostly re-checks; for a registry answer, where the manifests arrive inline, it
// is the only check there is. Both go through it so a remote catalogue can never
// be held to a weaker standard than the file one.
func ValidateCatalog(catalog []CatalogApp, platformVersion string) error {
	seenSlugs := make(map[string]string, len(catalog))
	seenIDs := make(map[string]bool, len(catalog))
	for _, app := range catalog {
		if app.ID == "" {
			return fmt.Errorf("catalog entry %q has no id", app.Slug)
		}
		if !IsValidSlug(app.Slug) {
			return fmt.Errorf("catalog app %q has an invalid slug %q", app.ID, app.Slug)
		}
		// A slug is a URL path segment in the store API and the key the shell
		// installs by, so two apps claiming one is not a cosmetic conflict:
		// whichever is listed first would answer for both.
		if other, taken := seenSlugs[app.Slug]; taken {
			return fmt.Errorf("catalog apps %s and %s both claim the slug %q", other, app.ID, app.Slug)
		}
		if seenIDs[app.ID] {
			return fmt.Errorf("catalog lists %s twice", app.ID)
		}
		seenSlugs[app.Slug], seenIDs[app.ID] = app.ID, true

		if app.Manifest.ID != app.ID {
			return fmt.Errorf("manifest for %s declares id %q but the catalog entry is %q",
				app.Slug, app.Manifest.ID, app.ID)
		}
		if err := ValidateManifest(app.Manifest, platformVersion); err != nil {
			return fmt.Errorf("validate manifest for %s: %w", app.ID, err)
		}
		if app.Manifest.Version != app.Version {
			return fmt.Errorf("catalog entry %s is version %q but its manifest declares %q",
				app.ID, app.Version, app.Manifest.Version)
		}
	}
	if err := validatePackageNames(catalog); err != nil {
		return err
	}
	if err := validatePermissionCodes(catalog); err != nil {
		return err
	}
	return validateClientIDs(catalog)
}

// validatePermissionCodes holds each permission code to one app. Installing an
// app hands its codes to the workspace's roles as that app says, so one that
// declared another's code would decide who holds it.
func validatePermissionCodes(catalog []CatalogApp) error {
	owner := map[string]string{}
	for _, app := range catalog {
		for _, perm := range app.Manifest.Permissions {
			if other, taken := owner[perm.Code]; taken && other != app.ID {
				return fmt.Errorf("catalog apps %s and %s both declare the permission %q", other, app.ID, perm.Code)
			}
			owner[perm.Code] = app.ID
		}
	}
	return nil
}

// validatePackageNames holds what the platform names after a package's slug to
// one package: its database roles (IsPackageRoleSlug) and its settings, where
// PKG_FOO_BAR_KEY is KEY of the package foo-bar and BAR_KEY of the package foo.
func validatePackageNames(catalog []CatalogApp) error {
	owner := map[string]string{}
	for _, app := range catalog {
		if !app.Manifest.IsPackage() || app.Manifest.Package == nil {
			continue
		}
		if !IsPackageRoleSlug(app.Slug) {
			return fmt.Errorf("catalog package %s has the slug %q: one ending in -tenant names another package's database role; give it another slug", app.ID, app.Slug)
		}
		for _, name := range app.Manifest.Package.Config {
			setting := PackageSetting(app.Slug, name)
			if other, taken := owner[setting]; taken && other != app.ID {
				return fmt.Errorf("catalog packages %s and %s would both read the setting %s", other, app.ID, setting)
			}
			owner[setting] = app.ID
		}
	}
	return nil
}

// validateClientIDs holds each sso_client_id to one app. A token is minted
// for the client a manifest names and handed to that manifest's app — in a
// tab, or to its tools — so an app naming another's client would receive
// tokens the other app accepts as its own. Nor may a client id be any app's
// id: a package app's token carries its app id as the audience.
func validateClientIDs(catalog []CatalogApp) error {
	ids := make(map[string]bool, len(catalog))
	for _, app := range catalog {
		ids[app.ID] = true
	}
	owner := map[string]string{}
	for _, app := range catalog {
		ext := app.Manifest.External
		if ext == nil || ext.SSOClientID == "" {
			continue
		}
		if other, taken := owner[ext.SSOClientID]; taken {
			return fmt.Errorf("catalog apps %s and %s both declare the sso_client_id %q", other, app.ID, ext.SSOClientID)
		}
		if ids[ext.SSOClientID] {
			return fmt.Errorf("catalog app %s declares an sso_client_id %q that is an app id", app.ID, ext.SSOClientID)
		}
		owner[ext.SSOClientID] = app.ID
	}
	return nil
}

// IsValidSlug reports whether a slug may name an app.
//
// Lowercase alphanumerics, hyphens and underscores, at most 64. It is a
// path-traversal guard first — a slug becomes a store URL segment and a
// manifest filename — and a naming rule second.
//
// Underscores are permitted because catalogue slugs used them. None of the
// platform's own carries one any more, but a slug is a third party's to choose
// and narrowing this would make an app in somebody's registry uninstallable
// without warning.
func IsValidSlug(slug string) bool {
	if slug == "" || len(slug) > 64 {
		return false
	}
	for _, ch := range slug {
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '-' && ch != '_' {
			return false
		}
	}
	return true
}
