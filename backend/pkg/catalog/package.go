/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// TypePackage is an app the platform installs and runs itself, from an image
// the catalogue names, without its code ever being compiled into this binary.
//
// It sits between the other two. A module is compiled in, so installing it is
// switching it on and updating it is rebuilding the platform. An external app
// runs on its publisher's servers, so its data lives there too. A package runs
// here — next to this platform's database, under this operator — and arrives,
// updates and leaves through the catalogue alone (docs/PACKAGES.md).
const TypePackage = "package"

// PackageSpec is what the platform needs to run a package.
//
// Deliberately short. Where the app serves its API, its screens and its health
// check are conventions (/api/, /ui/, /healthz) rather than fields, because a
// field is a thing two packages can disagree about and the host would then
// have to support both answers. The database schema is the app id's, for the
// same reason.
type PackageSpec struct {
	// Image is the container image, pinned by digest: repository@sha256:<hex>.
	// A tag is refused. The signed catalogue is what vouches for a package, and
	// a signature over a tag vouches for whatever the tag points at today.
	Image string `json:"image"`
	// Port is where the container listens.
	Port int `json:"port"`
	// Services are the host capabilities the app calls through the platform —
	// "eid.sign", "pdf.convert", "sms.send". A host that lacks one refuses the
	// install rather than starting an app that fails on its first request.
	Services []string `json:"services,omitempty"`
	// Config names the settings the operator supplies at install time, as
	// environment variable names. Values never travel in a manifest.
	Config []string `json:"config,omitempty"`
	// Public names what the package serves to anybody, without a session, at
	// /api/v1/apps/<slug>/public/<path>: "/verify/" (everything under it) or
	// "/terms" (that one path). The host forwards nothing else under /public/,
	// so a page reaches a stranger from this origin only if the signed
	// catalogue says it may.
	Public []string `json:"public,omitempty"`
	// MemoryMB and MilliCPU are what the container may use, for a package that
	// needs other than the runner's defaults (512 MB, one CPU). Zero is the
	// default; anything else stays within the bounds below.
	MemoryMB int `json:"memory_mb,omitempty"`
	MilliCPU int `json:"milli_cpu,omitempty"`
}

// The bounds a manifest's container limits stay within.
const (
	MinPackageMemoryMB = 64
	MaxPackageMemoryMB = 4096
	MinPackageMilliCPU = 100
	MaxPackageMilliCPU = 4000
)

// IsPackageRoleSlug reports whether slug may name a package beside every other.
// The platform makes the package's database role from it, and gives each
// package a second role with "_tenant" after the first: a package called
// <x>-tenant would sign in as the second role of the package <x>.
func IsPackageRoleSlug(slug string) bool {
	return !strings.HasSuffix(strings.ReplaceAll(slug, "_", "-"), "-tenant")
}

// PackageSetting is the environment variable an operator gives a package's
// setting (PackageSpec.Config) in: PKG_<SLUG>_<NAME>.
func PackageSetting(slug, name string) string {
	return "PKG_" + strings.ToUpper(strings.ReplaceAll(slug, "-", "_")) + "_" + name
}

// ServesPublicly reports whether path — under /public/, starting with "/" — is
// one the package declares public: an entry itself, or below one ending in "/".
func (p PackageSpec) ServesPublicly(path string) bool {
	for _, declared := range p.Public {
		if path == declared || (strings.HasSuffix(declared, "/") && strings.HasPrefix(path, declared)) {
			return true
		}
	}
	return false
}

// IsPackage reports whether the platform runs this app from an image.
func (m Manifest) IsPackage() bool { return m.Type == TypePackage }

// IsCompiled reports whether the app's code is a Go module in this binary —
// the only kind whose permissions, menus and migrations come from the module
// rather than from the manifest.
func (m Manifest) IsCompiled() bool { return m.Type == "" || m.Type == TypeModule }

var reservedConfig = map[string]bool{"PORT": true, "DATABASE_URL": true, "PATH": true, "HOME": true, "HOSTNAME": true}

var (
	pinnedImage = regexp.MustCompile(`^[a-z0-9][a-z0-9.:/_-]*@sha256:[a-f0-9]{64}$`)
	serviceName = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z][a-z0-9_]*)+$`)
	configName  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	publicPath  = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,200}$`)
)

func validatePackage(m Manifest) error {
	if m.External != nil {
		return fmt.Errorf("package %s carries an external section", m.ID)
	}
	// The same reasoning as an external app's: it is not compiled in, so it may
	// not present itself as the shell.
	if m.Chrome {
		return fmt.Errorf("package %s cannot be shell chrome", m.ID)
	}
	p := m.Package
	if p == nil {
		return fmt.Errorf("package %s must declare a package section", m.ID)
	}
	if !pinnedImage.MatchString(p.Image) {
		return fmt.Errorf("package %s: image must be pinned by digest (repository@sha256:<64 hex>), got %q", m.ID, p.Image)
	}
	if p.Port < 1 || p.Port > 65535 {
		return fmt.Errorf("package %s: port %d is out of range", m.ID, p.Port)
	}
	for _, s := range p.Services {
		if !serviceName.MatchString(s) {
			return fmt.Errorf("package %s: service %q is not a dotted name like \"eid.sign\"", m.ID, s)
		}
	}
	for _, c := range p.Config {
		if !configName.MatchString(c) {
			return fmt.Errorf("package %s: config %q is not an environment variable name", m.ID, c)
		}
		// What the platform sets for the container is not the package's to
		// name: a setting called DATABASE_URL would replace its own role.
		if reservedConfig[c] || strings.HasPrefix(c, "NEXUS_") {
			return fmt.Errorf("package %s: config %q is set by the platform", m.ID, c)
		}
	}
	for _, path := range p.Public {
		segments := strings.Split(path, "/")
		if !publicPath.MatchString(path) || strings.Contains(path, "//") || slices.Contains(segments, "..") || slices.Contains(segments, ".") {
			return fmt.Errorf("package %s: public path %q must start with / and stay inside /public/", m.ID, path)
		}
	}
	if p.MemoryMB != 0 && (p.MemoryMB < MinPackageMemoryMB || p.MemoryMB > MaxPackageMemoryMB) {
		return fmt.Errorf("package %s: memory_mb %d is outside %d–%d", m.ID, p.MemoryMB, MinPackageMemoryMB, MaxPackageMemoryMB)
	}
	if p.MilliCPU != 0 && (p.MilliCPU < MinPackageMilliCPU || p.MilliCPU > MaxPackageMilliCPU) {
		return fmt.Errorf("package %s: milli_cpu %d is outside %d–%d", m.ID, p.MilliCPU, MinPackageMilliCPU, MaxPackageMilliCPU)
	}
	// A package's screens are its own: a menu entry is a path inside the app,
	// which the shell opens at /app/<slug><path>.
	for _, item := range m.Menus {
		if item.ExternalURL != "" {
			return fmt.Errorf("package %s: menu %q has an external_url; a package menu is a path inside the app", m.ID, item.ID)
		}
		if item.Path != "" && (!strings.HasPrefix(item.Path, "/") || strings.Contains(item.Path, "..")) {
			return fmt.Errorf("package %s: menu %q path %q must start with / and stay inside the app", m.ID, item.ID, item.Path)
		}
	}
	return nil
}
