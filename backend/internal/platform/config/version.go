/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package config

// PlatformVersion is the semver the app-store manifests are validated against.
//
// It is a var rather than a const so a release build can stamp the version it
// actually is:
//
//	go build -ldflags "-X github.com/gerege-systems/nexus-govstack/backend/internal/platform/config.PlatformVersion=1.2.0"
//
// A manifest names the platform it needs (`"platform": ">=1.1.0"`), and a store
// that separates from this binary has to be told which platform is asking. A
// constant would have every deployment claim 1.0.0 for ever, so every app would
// look compatible with every instance. The default below is what an unstamped
// build reports; whatever is injected must be valid semver, because manifest
// validation parses it.
//
// It is the release this source is. CI checks it against the newest
// `## [x.y.z]` heading in CHANGELOG.md, so a release cannot ship carrying an
// older release's number (it said 1.1.0 through 1.32.0).
var PlatformVersion = "1.197.0"

// ProductVersion is the version of the product this binary is — a
// distribution's own (e-Notary, the App Store), which host.Options.Version
// sets. The shell's footer names it; the core's version is
// PlatformVersion. Empty when the product declares none.
var ProductVersion string
