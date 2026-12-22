/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Package nexus is the contract between this platform and the apps built on it.
 *
 * Everything in `internal/` is closed to other repositories — that is the Go
 * language rule, not a policy — and until this package existed the only way to
 * build a product on Gerege Nexus was to fork it. One fork per product means
 * every fix is applied once per product for ever, which is the failure this
 * package exists to prevent. What is here is what an app module needs in order
 * to be an app module, and nothing else:
 *
 *	Module            what a module is, and what the platform will ask of it
 *	Register          how a module joins the binary it is compiled into
 *	Dependency        what it needs installed first
 *	PermissionDefinition, MenuDefinition   what it declares to the platform
 *
 * The implementations stay in `internal/`. This package is a contract, and a
 * contract that also contained the machinery would drag the machinery into the
 * semver promise with it.
 *
 * # Stability
 *
 * This package is versioned with the module and does not break inside a major
 * version. That is the whole point of it: a distribution repository pins
 * `github.com/gerege-systems/nexus-govstack/backend vX.Y.Z` and expects its
 * modules to keep compiling until X changes. Anything that would break a
 * caller goes through deprecation and one major cycle — see CONTRIBUTING.
 *
 * The platform's own modules (in this repository, today, the API gateway) are
 * written against this package rather than against `internal/`. That is deliberate: an SDK its author does not use
 * is an SDK nobody has tried.
 */
package nexus

import (
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// Dependency describes an app module dependency and semver constraint.
type Dependency struct {
	ID                string `json:"id"`
	VersionConstraint string `json:"version_constraint"`
}

// PermissionDefinition defines an RBAC permission provided by a module.
type PermissionDefinition struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// AdminOnly withholds this permission from the default manager and user
	// roles when the app is installed. The workspace administrator still receives
	// it, and it can still be handed to any role by hand from Access control.
	//
	// It exists because the installer otherwise decides who gets a permission
	// by looking at the end of its code: anything ending `.read` is granted to
	// every member. That is a fine default for reading this workspace's own
	// rows and a bad one for reading somebody's national registry record, which
	// is a `.read` by grammar and an administrative act by consequence.
	AdminOnly bool `json:"admin_only,omitempty"`

	// DefaultRoles names the system roles this permission is granted to when
	// the app is installed. Valid values are "manager" and "user"; the workspace
	// administrator receives every permission regardless.
	//
	// It exists because until now a module could not say. The installer decided
	// by reading the end of the code — `.read` to everybody, `.manage` to
	// managers — and anything that did not fit the grammar was named in the
	// installer itself. Five `gov.*` codes were, and stayed there after
	// gov-services moved to gerege-gov: a permission this binary does not have,
	// granted by a switch this binary still runs. A module outside this
	// repository had no way in at all, so its only option was to name its
	// permissions to suit somebody else's suffix rule.
	//
	// AdminOnly wins, and a definition that sets both is refused rather than
	// reconciled: the two say opposite things, and quietly merging opposite
	// statements about who may do what is how a permission goes missing.
	DefaultRoles []string `json:"default_roles,omitempty"`

	// RootOnly gives this permission to one person in a workspace: its
	// root, the director who founded it through e-ID (RoleRoot). Not the workspace
	// administrator, not a default role, and Access control refuses to hand it
	// to any role by hand. RequirePermission does not wave an administrator
	// through for it either.
	//
	// It exists for the acts a workspace's director answers for personally
	// — its seal, the director's own signature — which an administrator the
	// director appointed must not be able to take or give away.
	//
	// RootOnly with AdminOnly or DefaultRoles is refused: each names somebody
	// else who should have it.
	RootOnly bool `json:"root_only,omitempty"`
}

// The system roles a permission may be granted to by default. Not an exhaustive
// list of roles — a workspace creates as many as it likes in Access control — but
// of the ones that exist before anybody has configured anything.
const (
	DefaultRoleManager = "manager"
	DefaultRoleUser    = "user"
)

// RoleRoot is the code of a workspace's root role: held by exactly one
// member, the director who founded it (registry.found_organisation), and the
// only role a RootOnly permission is granted to.
const RoleRoot = "root"

// Validate reports whether a permission definition contradicts itself.
//
// Called by the installer before anything is written, and by
// catalog.ValidateManifest so that an external app's declaration is held to the
// same rule as a compiled module's. A manifest arrives from a registry; a
// module is compiled here. Neither is a reason to check one and not the other.
func (p PermissionDefinition) Validate() error {
	if p.RootOnly && (p.AdminOnly || len(p.DefaultRoles) > 0) {
		return fmt.Errorf("permission %s is RootOnly and also AdminOnly or asks for default roles %v; "+
			"root-only means nobody but the workspace's root has it", p.Code, p.DefaultRoles)
	}
	if p.AdminOnly && len(p.DefaultRoles) > 0 {
		return fmt.Errorf("permission %s is AdminOnly and also asks for default roles %v; "+
			"the two say opposite things about who may do this", p.Code, p.DefaultRoles)
	}
	for _, role := range p.DefaultRoles {
		if role != DefaultRoleManager && role != DefaultRoleUser {
			return fmt.Errorf("permission %s asks for the default role %q; only %q and %q exist "+
				"before a workspace has configured anything", p.Code, role, DefaultRoleManager, DefaultRoleUser)
		}
	}
	return nil
}

// Deprecated: an app names its own groups now (see MenuDefinition). These
// were the two fixed headers every app used to get, «Модуль» and «Тохиргоо»;
// MenuDefinition.Group is ignored and they stay only so an app that still sets
// it compiles until it declares its groups.
const (
	MenuGroupModules  = "modules"
	MenuGroupSettings = "settings"
)

// The platform's places an app's menu entry may go to (MenuDefinition.Place).
const (
	PlaceInbox    = "inbox"
	PlaceOutbox   = "outbox"
	PlaceSettings = "settings"
	// PlaceServices is «Үйлчилгээ»: what the app does for a citizen, a card
	// each, grouped by app (an icon each on a phone).
	PlaceServices = "services"
)

// MenuDefinition defines a navigation menu item for an app module.
type MenuDefinition struct {
	ID       string `json:"id"`
	AppID    string `json:"app_id,omitempty"`
	AppName  string `json:"app_name,omitempty"`
	ParentID string `json:"parent_id,omitempty"`
	Label    string `json:"label"`
	Path     string `json:"path,omitempty"`
	// ExternalURL is set instead of Path by an app that lives outside this
	// platform. The two are alternatives, not a pair: Path is a route in this
	// application and ExternalURL is somewhere else entirely, so the shell
	// renders one as a link it owns and the other as a link it is only
	// pointing at.
	ExternalURL string `json:"external_url,omitempty"`
	// Frame is one of the module's own pages, "/r/<AppSlug(id)>/…" (see
	// PageServer and ValidateFrame). The menu points the entry at the shell's
	// frame screen, which draws that page inside the workspace layout; Path is
	// replaced. A personal caller is pointed at the same page under
	// /r/me/<slug>/ (PersonPageServer). An entry whose module serves no pages
	// for the caller's surface, or whose Frame is invalid, is left out.
	Frame string `json:"-"`
	// Badge is an API path on this site, "/api/…" (see ValidateBadge), that
	// answers GET with {"count": n}: the shell polls it and shows n on this
	// entry's row and on the app's rail tile. An invalid Badge is dropped; the
	// entry stays.
	Badge string `json:"badge,omitempty"`
	Icon  string `json:"icon"`
	Order int    `json:"order"`
	// Surface, on an app the manifest describes (an external app or a
	// package), is the one surface this entry belongs to — "user" or
	// "workspace" — when the app has both and their screens differ. Empty is
	// every surface the app has. A compiled module with both surfaces names it
	// the same way: a service is where it starts, a citizen's home or a workspace.
	Surface string `json:"surface,omitempty"`

	// Request marks an entry as a kind of request the app takes — «Чөлөөний
	// хүсэлт», «Гарын үсэг хүсэх» — rather than a screen of its menu: Path (or
	// Frame, ExternalURL) is where its form is. The platform leaves it out of
	// the menu (GET /menus) and lists it, with every other installed app's, where
	// a person makes a request: a service on «Үйлчилгээ» (GET /menus/requests). The rest — the
	// label and its Labels, Icon, Order, Surface, the app's read permission —
	// works as it does for any entry.
	Request bool `json:"request,omitempty"`

	// Place puts an entry in one of the platform's own places instead of the
	// app's menu: PlaceInbox («Ирсэн» — what came to the person: documents to
	// sign, approvals waiting), PlaceOutbox («Илгээсэн» — what they sent) or
	// PlaceSettings (a row in the platform's «Тохиргоо» group). An app has no
	// Inbox, Outbox or Settings of its own: the Inbox and Outbox show the
	// entry's screen as a tab named for the app, «Тохиргоо» lists it as a row.
	// PlaceServices puts it on «Үйлчилгээ» as a card under the app's name:
	// every service the app offers a citizen is declared there.
	// Empty is the app's own menu.
	Place string `json:"place,omitempty"`
	// Description is a line under the label where the entry is a card — a
	// service (PlaceServices). Descriptions holds it per locale, as Labels does.
	Description  string            `json:"description,omitempty"`
	Descriptions map[string]string `json:"descriptions,omitempty"`

	// Deprecated: ignored. An app's menu is its own groups: an entry with no
	// Path, ExternalURL or Frame (and no ParentID) is a group, named for what
	// is in it — «Гэрээ», «Загвар», «Тайлан» — and every other entry names its
	// group by ParentID. There are no fixed «Модуль» and «Тохиргоо» headers any
	// more; an entry that names no group of its own app goes into one named
	// after the app.
	Group string `json:"-"`

	// AppOrder and AppChrome describe the *app* this entry belongs to rather
	// than the entry itself, and the platform fills them in from the app's
	// manifest — a module does not set them, the same as AppID and AppName.
	//
	// They are here because the shell had them hard-coded. Layout.tsx carried a
	// list of nine app ids in source order and a constant naming the one app it
	// draws as part of itself; six of the nine had already left this repository
	// and the list still named them. Where an app sits in the chrome is a
	// property of the app, so it travels with the app.
	AppOrder int `json:"app_order,omitempty"`
	// AppChrome marks an app the shell presents as part of itself rather than
	// as a tile in the app rail — see catalog.Manifest.Chrome.
	AppChrome bool `json:"app_chrome,omitempty"`
	// AppIcon names the tile's icon when it should not be the first screen's:
	// a profile app whose first screen is a dashboard still wants a person on
	// its tile. Empty means the first linkable entry's icon, as before.
	AppIcon string `json:"app_icon,omitempty"`
	// AppShortName is the app's name under its rail tile (catalog.Manifest.ShortName);
	// empty means AppName.
	AppShortName string `json:"app_short_name,omitempty"`

	// Labels holds per-locale overrides keyed by ISO 639-1 code. The menu API
	// resolves Label from the caller's locale before responding, so the client
	// never has to translate server-owned content. A manifest carries them as
	// "labels", which is how an app outside this repository names its groups
	// and screens in Mongolian; the menu API does not send them back.
	Labels map[string]string `json:"labels,omitempty"`
}

// LocalizedLabel returns the label for the requested locale, falling back to
// the default Label when no translation exists.
func (m MenuDefinition) LocalizedLabel(locale string) string {
	if label, ok := m.Labels[locale]; ok && label != "" {
		return label
	}
	return m.Label
}

// Module defines the contract every compile-time app module must implement.
//
// A module is a Go type with these seven methods and a constructor that calls
// Register. The platform owns HTTP, sessions, the database and the store; a
// module owns its own routes, its own tables and what it declares here.
//
// RegisterRoutes is handed the root router rather than a pre-scoped group, and
// the middleware it is given carries two decisions the platform has already
// made: whether this workspace has the app installed, and — for apps the platform
// knows a permission prefix for — whether the caller may make this kind of
// request. A module that wants a finer split applies its own permission
// middleware on top, which is what most of them do.
//
// Whether a route ends up behind that middleware is the module's own line of
// code, so each route says who may call it — see RouteAccess. One that says
// nothing is served as before and named in the log at start-up.
type Module interface {
	ID() string
	Name() string
	Version() string
	Dependencies() []Dependency
	Permissions() []PermissionDefinition
	Menus() []MenuDefinition
	RegisterRoutes(r chi.Router, workspaceAuthMiddleware func(http.Handler) http.Handler)
}

// AccessPolicy is how a module asks the platform to enforce permissions on its
// behalf. Implementing it is optional; a module that does not is gated only by
// whether the workspace has it installed, and is expected to check permissions
// itself.
//
// It exists because the platform used to hold this knowledge in two switch
// statements keyed by app ID — one deciding whether a menu entry is visible,
// one deciding whether a request is allowed. Both listed every app by name, and
// a module that lives in another repository cannot add itself to a switch in
// this one. The consequence was not a compile error but a silent downgrade: an
// extracted app would keep working, keep appearing in the sidebar, and stop
// being gated. A permission check that disappears quietly during a refactor is
// the worst shape this kind of bug can take, so the knowledge now lives with
// the module that owns it.
//
// Both methods may return the empty string, and empty is a real answer rather
// than an omission — it says the platform should not gate this. Saying it out
// loud is the point: silence used to mean both "no permission needed" and "this
// module checks for itself", and nothing in the code could tell them apart.
type AccessPolicy interface {
	// MenuPermission is the permission a member must hold for this app's
	// entries to appear in the navigation menu. Empty means every member of a
	// workspace that has the app installed sees them.
	//
	// This is about visibility, not access: hiding a menu entry is not a
	// security boundary, and the routes behind it are gated separately.
	MenuPermission() string

	// RoutePermissionPrefix asks the platform to gate every route this module
	// registers: `prefix.read` for GET and HEAD, `prefix.manage` for anything
	// that can change something. Empty means the platform gates nothing beyond
	// the installation check, which is the right answer for a module whose
	// rules are finer than the method can express — an approval step that
	// depends on which unit the applicant belongs to cannot be derived from
	// the verb.
	RoutePermissionPrefix() string
}

// MenuPermissionOf and RoutePermissionPrefixOf read a module's access policy,
// answering empty for a module that declares none. They exist so callers do not
// each repeat the type assertion and, more importantly, so there is one place
// that decides what a module's silence means.
func MenuPermissionOf(m Module) string {
	if p, ok := m.(AccessPolicy); ok {
		return p.MenuPermission()
	}
	return ""
}

func RoutePermissionPrefixOf(m Module) string {
	if p, ok := m.(AccessPolicy); ok {
		return p.RoutePermissionPrefix()
	}
	return ""
}
