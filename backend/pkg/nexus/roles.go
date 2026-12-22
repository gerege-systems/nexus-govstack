/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// RoleTemplate is a role an app suggests to every workspace that installs
// it: a school app's «Багш» or «Нягтлан», holding the app's permissions that
// person needs. The installer creates it in the workspace's Access control
// the first time the app (or a version of it that adds the template) is
// installed there, and from then on it is the workspace's own role like any
// other: an administrator renames it, changes what it holds, gives it to people
// or deletes it, and no later install or upgrade puts back what they changed.
//
// It exists because the default manager and user roles are the only two that
// exist before somebody configures access, and an app whose people do
// different jobs left every workspace to build the same roles by hand.
//
// Permissions names codes of the app's own permissions only, none of them
// root-only: a template is the app's opinion about its own screens, not a way
// for an app to hand out another app's rights, the platform's, or the root's.
// Two apps may declare a template with the same Code — the base app's
// «Багш» and an attendance add-on's — and the role is then created by whichever
// is installed first and receives each app's permissions as that app arrives.
type RoleTemplate struct {
	// Code is the role's code in the workspace, namespaced by convention
	// (eduge.teacher) so that it does not meet a role an administrator made.
	Code string `json:"code"`
	// Name is what Access control shows, in the language the app's
	// workspaces work in.
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Permissions []string `json:"permissions"`
}

// RoleTemplates is implemented by a module that suggests roles. An external or
// package app states them in its manifest (catalog.Manifest.Roles).
type RoleTemplates interface {
	RoleTemplates() []RoleTemplate
}

// RoleTemplatesOf is m's templates, or nil when it suggests none.
func RoleTemplatesOf(m any) []RoleTemplate {
	if r, ok := m.(RoleTemplates); ok {
		return r.RoleTemplates()
	}
	return nil
}

// roleTemplateCode is Access control's own rule for a role code.
var roleTemplateCode = regexp.MustCompile(`^[a-z][a-z0-9_.-]{1,62}[a-z0-9]$`)

// reservedRoleCodes are the roles the platform itself places.
var reservedRoleCodes = map[string]bool{"admin": true, RoleRoot: true, DefaultRoleManager: true, DefaultRoleUser: true}

// ValidateRoleTemplates reports whether an app's templates can be kept as
// stated: each code valid and once, not a role the platform places, a name
// that fits, and every permission one of the app's own (permissions) that is
// not root-only. Called by the installer before anything is written, and by
// catalog.ValidateManifest.
func ValidateRoleTemplates(templates []RoleTemplate, permissions []PermissionDefinition) error {
	own := make(map[string]bool, len(permissions))
	for _, p := range permissions {
		if !p.RootOnly {
			own[p.Code] = true
		}
	}
	seen := make(map[string]bool, len(templates))
	for _, t := range templates {
		if !roleTemplateCode.MatchString(t.Code) {
			return fmt.Errorf("role template %q: the code is not a role code", t.Code)
		}
		if reservedRoleCodes[t.Code] {
			return fmt.Errorf("role template %q: the platform places that role itself", t.Code)
		}
		if seen[t.Code] {
			return fmt.Errorf("role template %q is declared twice", t.Code)
		}
		seen[t.Code] = true
		if name := strings.TrimSpace(t.Name); name == "" || utf8.RuneCountInString(name) > 255 {
			return fmt.Errorf("role template %q: the name is empty or longer than 255 letters", t.Code)
		}
		if utf8.RuneCountInString(t.Description) > 4000 {
			return fmt.Errorf("role template %q: the description is longer than 4000 letters", t.Code)
		}
		for _, code := range t.Permissions {
			if !own[code] {
				return fmt.Errorf("role template %q names %q, which is not one of the app's own permissions "+
					"(or is root-only)", t.Code, code)
			}
		}
	}
	return nil
}
