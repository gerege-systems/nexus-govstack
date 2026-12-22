/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
)

// A compiled module's own screens.
//
// A distribution cannot add a page to the core's Next.js app, so a module that
// wants a screen of its own serves it itself, as HTML, from the same origin as
// the shell. The platform mounts those pages under /r/<AppSlug(id)>/ and the
// shell draws them in a same-origin frame inside its own layout — the menu,
// the workspace switcher and the native shell stay where they are. The frame
// carries the session cookie like any other request on this origin, so a page
// calls the module's own /api/v1/… with credentials and no second sign-in.
//
// /r/ is the one prefix the platform lets its own pages frame
// (X-Frame-Options: SAMEORIGIN, CSP frame-ancestors 'self'); everything else
// stays DENY. docs/SHELL_CONTRACT.md has what the frame is told.

// PageServer is a module that serves workspace pages. r is already at
// /r/<AppSlug(id)>, and gate is the same workspace gate RegisterRoutes is
// given — a signed-in member of a workspace that has the app installed. The
// platform applies it to the whole mount as well, so a page the module forgets
// to wrap is still closed.
type PageServer interface {
	RegisterPages(r chi.Router, gate func(http.Handler) http.Handler)
}

// UserPageServer is the person-surface counterpart, mounted at
// /r/me/<AppSlug(id)> behind the person gate (see UserApp). A personal
// caller's menu points a MenuDefinition.Frame here rather than at the
// workspace tree.
type UserPageServer interface {
	RegisterUserPages(r chi.Router, userGate func(http.Handler) http.Handler)
}

// AppSlug is the short form of an app id the platform uses in paths: the last
// dot-separated segment with underscores as hyphens ("mn.eproperty.units" →
// "units"). It is the <slug> of /apps/<slug>/… and /r/<slug>/….
func AppSlug(appID string) string {
	slug := appID
	if idx := strings.LastIndex(appID, "."); idx >= 0 {
		slug = appID[idx+1:]
	}
	return strings.ReplaceAll(slug, "_", "-")
}

// pageSegment is one path segment a frame may name: unreserved characters
// only, so nothing in it can be read as a scheme, a query or another path.
var pageSegment = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

// ValidateFrame reports whether m.Frame is a page of app appID: a path that
// starts with /r/<AppSlug(appID)>/, with no scheme, query, fragment, empty
// segment or dot segment. An empty Frame is valid.
func (m MenuDefinition) ValidateFrame(appID string) error {
	if m.Frame == "" {
		return nil
	}
	if m.ExternalURL != "" {
		return fmt.Errorf("menu %s sets both Frame and ExternalURL", m.ID)
	}
	prefix := "/r/" + AppSlug(appID) + "/"
	rest, ok := strings.CutPrefix(m.Frame, prefix)
	if !ok {
		return fmt.Errorf("menu %s: Frame %q must start with %s", m.ID, m.Frame, prefix)
	}
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" {
		return nil
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "." || seg == ".." || !pageSegment.MatchString(seg) {
			return fmt.Errorf("menu %s: Frame %q is not a plain path under %s", m.ID, m.Frame, prefix)
		}
	}
	return nil
}

// ValidateBadge reports whether m.Badge is an API path on this site: one that
// starts with /api/, with no scheme, query, fragment, empty segment, dot
// segment or trailing slash. An empty Badge is valid.
func (m MenuDefinition) ValidateBadge() error {
	if m.Badge == "" {
		return nil
	}
	rest, ok := strings.CutPrefix(m.Badge, "/api/")
	if !ok {
		return fmt.Errorf("menu %s: Badge %q must start with /api/", m.ID, m.Badge)
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "." || seg == ".." || !pageSegment.MatchString(seg) {
			return fmt.Errorf("menu %s: Badge %q is not a plain path under /api/", m.ID, m.Badge)
		}
	}
	return nil
}
