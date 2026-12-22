/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The rules that keep an app apart from the platform, and how strictly they
 * hold (settings.AppsIsolation). See docs/PACKAGES.md and docs/APPS.md.
 */

package apps

import (
	"cmp"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/telemetry"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// The isolation rules, as the counter's label and the configuration warning name them.
const (
	// A package whose manifest names no package.memory_mb and
	// package.milli_cpu: under enforce its container runs as uid 65532,
	// without swap, at the runner's defaults (packagerunner.containerFor).
	ruleContainer = "package_container"
	// A /public/ path the manifest does not declare (package.public).
	rulePublicPath = "package_public_path"
	// A document (HTML, SVG, XML) a package serves without a sandbox of its
	// own, which enforce sandboxes (packageDocumentCSP).
	ruleDocument = "package_document"
	// An app's tab whose launch URL is on the deployment's own site
	// (catalog.ValidateEmbedOrigin).
	ruleSameSite = "tab_same_site"
)

// isolationRules is what the configuration warning says of each rule, in both languages.
var isolationRules = map[string]struct{ mn, en string }{
	ruleContainer: {
		mn: "манифест package.memory_mb, package.milli_cpu-г зарлаагүй; enforce үед контейнер image-ийн USER биш uid 65532-оор " +
			"(бичих нь зөвхөн /tmp), swap-гүй, 512 MB / 1 CPU-ээр асна",
		en: "the manifest names no package.memory_mb and package.milli_cpu; under enforce the container runs as uid 65532, " +
			"not its image's USER (writing only /tmp), without swap, at 512 MB / 1 CPU",
	},
	rulePublicPath: {
		mn: "package.public-д зарлаагүй /public/ зам үйлчилсэн; enforce үед 404",
		en: "served a /public/ path its package.public does not declare; 404 under enforce",
	},
	ruleDocument: {
		mn: "өөрийн sandbox CSP-гүй HTML/SVG/XML үйлчилсэн; enforce үед opaque origin-д нээгдэнэ (storage, cookie, " +
			"өөрийн API-г CORS-гүй дуудах ажиллахгүй)",
		en: "served a document without a sandbox CSP of its own; under enforce it opens in an opaque origin (no storage, " +
			"no cookies, no call to its own API without CORS)",
	},
	ruleSameSite: {
		mn: "launch_url нь энэ суулгацын өөрийн site дээр; enforce үед нээгдэхгүй (403)",
		en: "its launch_url is on this deployment's own site; refused (403) under enforce",
	},
}

// isolationEnforced reports whether the deployment applies the isolation
// rules rather than only reporting what they would refuse.
func isolationEnforced() bool {
	return settings.Get(settings.AppsIsolation) == settings.IsolationEnforce
}

// declaresLimits reports whether a package's manifest names both its
// container limits: one built for the container rule.
func declaresLimits(spec *catalog.PackageSpec) bool {
	return spec != nil && spec.MemoryMB > 0 && spec.MilliCPU > 0
}

// maxIsolationWarnings bounds what one process remembers. App ids come from the
// signed catalogue, so the bound is never met in practice.
const maxIsolationWarnings = 256

type isolationKey struct{ rule, appID string }

// isolationWarnings is what warn let through in this process: each counted
// every time, logged and listed in /admin once per rule and app.
type isolationWarnings struct {
	mu   sync.Mutex
	seen map[isolationKey]struct{}
}

// violation records that rule would have refused appID under enforce.
func (w *isolationWarnings) violation(rule, appID string) {
	telemetry.RecordIsolationViolation(rule)
	key := isolationKey{rule, appID}
	w.mu.Lock()
	_, seen := w.seen[key]
	first := !seen && len(w.seen) < maxIsolationWarnings
	if first {
		if w.seen == nil {
			w.seen = map[isolationKey]struct{}{}
		}
		w.seen[key] = struct{}{}
	}
	w.mu.Unlock()
	if first {
		slog.Warn("app isolation: let through because apps.isolation is warn; enforce would refuse it",
			"rule", rule, "app_id", appID)
	}
}

// list is the configuration warnings for what warn let through,
// sorted; nothing while the rules are enforced.
func (w *isolationWarnings) list() []string {
	if isolationEnforced() {
		return nil
	}
	w.mu.Lock()
	keys := make([]isolationKey, 0, len(w.seen))
	for key := range w.seen {
		keys = append(keys, key)
	}
	w.mu.Unlock()
	slices.SortFunc(keys, func(a, b isolationKey) int {
		return cmp.Or(strings.Compare(a.appID, b.appID), strings.Compare(a.rule, b.rule))
	})
	warnings := make([]string, 0, len(keys))
	for _, key := range keys {
		text := isolationRules[key.rule]
		warnings = append(warnings, "Апп тусгаарлалт (apps.isolation = warn, "+key.rule+"): "+key.appID+" — "+text.mn+". / "+
			"App isolation ("+key.rule+"): "+key.appID+" — "+text.en+".")
	}
	return warnings
}

// IsolationWarnings are the configuration warnings for the apps
// that apps.isolation = enforce would hold back: what warn has let through
// since this process started.
func (ai *AppInstaller) IsolationWarnings() []string { return ai.isolation.list() }
