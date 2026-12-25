/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package catalog_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

const aDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// aPackage is the smallest package that validates.
func aPackage() catalog.Manifest {
	m := aManifest()
	m.Type = catalog.TypePackage
	m.Package = &catalog.PackageSpec{Image: "ghcr.io/gerege-systems/contract@" + aDigest, Port: 8080}
	return m
}

// The manifest a publisher writes for a package, as JSON, reads back into the
// fields the host acts on — this is the shape docs/PACKAGES.md promises.
func TestAPackageManifestReadsAsDocumented(t *testing.T) {
	raw := `{
	  "id": "mn.contract.contracts", "name": "Contracts", "version": "2.0.0",
	  "type": "package", "platform": ">=1.50.0 <2.0.0", "surfaces": ["user", "workspace"],
	  "package": {
	    "image": "ghcr.io/gerege-systems/contract-mn@` + aDigest + `",
	    "port": 8080,
	    "services": ["eid.sign", "pdf.convert", "sms.send"],
	    "config": ["CONTRACT_PUBLIC_ORIGIN"]
	  },
	  "dependencies": [], "permissions": [],
	  "menus": [{"id": "contract_list", "label": "Contracts", "path": "/contracts", "icon": "scroll-text"}]
	}`
	var m catalog.Manifest
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateManifest(m, "1.50.0"); err != nil {
		t.Fatalf("the documented example is refused: %v", err)
	}
	if !m.IsPackage() || m.Package.Port != 8080 || len(m.Package.Services) != 3 {
		t.Errorf("package section did not read back: %+v", m.Package)
	}
}

func TestAPackageIsHeldToItsImageAndItsShape(t *testing.T) {
	with := func(change func(*catalog.Manifest)) catalog.Manifest {
		m := aPackage()
		change(&m)
		return m
	}
	for _, refused := range []struct {
		why      string
		manifest catalog.Manifest
	}{
		{"no package section", with(func(m *catalog.Manifest) { m.Package = nil })},
		{"an image by tag, which a signature cannot pin",
			with(func(m *catalog.Manifest) { m.Package.Image = "ghcr.io/gerege-systems/contract:2.0.0" })},
		{"a short digest", with(func(m *catalog.Manifest) { m.Package.Image = "ghcr.io/x@sha256:abc" })},
		{"no port", with(func(m *catalog.Manifest) { m.Package.Port = 0 })},
		{"a port out of range", with(func(m *catalog.Manifest) { m.Package.Port = 70000 })},
		{"a service that is not a dotted name", with(func(m *catalog.Manifest) { m.Package.Services = []string{"sign"} })},
		{"a config that is not an env name", with(func(m *catalog.Manifest) { m.Package.Config = []string{"api key"} })},
		{"an external section as well", with(func(m *catalog.Manifest) {
			m.External = &catalog.ExternalSpec{LaunchURL: "https://elsewhere.test/"}
		})},
		{"an unknown surface", with(func(m *catalog.Manifest) { m.Surfaces = []string{"console"} })},
		{"shell chrome", with(func(m *catalog.Manifest) { m.Chrome = true })},
		{"a menu leaving the app", with(func(m *catalog.Manifest) {
			m.Menus = []nexus.MenuDefinition{{ID: "x", Label: "X", Path: "/../admin"}}
		})},
		{"a menu for a surface the app does not have", with(func(m *catalog.Manifest) {
			m.Surfaces = []string{"workspace"}
			m.Menus = []nexus.MenuDefinition{{ID: "x", Label: "X", Path: "/x", Surface: "user"}}
		})},
		{"a menu for the console", with(func(m *catalog.Manifest) {
			m.Menus = []nexus.MenuDefinition{{ID: "x", Label: "X", Path: "/x", Surface: "console"}}
		})},
		{"a menu with an external_url", with(func(m *catalog.Manifest) {
			m.Menus = []nexus.MenuDefinition{{ID: "x", Label: "X", ExternalURL: "https://elsewhere.test/"}}
		})},
		{"more memory than the cap", with(func(m *catalog.Manifest) { m.Package.MemoryMB = catalog.MaxPackageMemoryMB + 1 })},
		{"too little memory to start", with(func(m *catalog.Manifest) { m.Package.MemoryMB = 1 })},
		{"more CPU than the cap", with(func(m *catalog.Manifest) { m.Package.MilliCPU = catalog.MaxPackageMilliCPU + 1 })},
		{"a negative CPU", with(func(m *catalog.Manifest) { m.Package.MilliCPU = -1 })},
	} {
		if err := catalog.ValidateManifest(refused.manifest, ""); err == nil {
			t.Errorf("a package with %s was accepted", refused.why)
		}
	}

	module := aManifest()
	module.Package = &catalog.PackageSpec{Image: "ghcr.io/x@" + aDigest, Port: 1}
	if err := catalog.ValidateManifest(module, ""); err == nil {
		t.Error("a module carrying a package section was accepted")
	}
	external := aManifest()
	external.Type = catalog.TypeExternal
	external.External = &catalog.ExternalSpec{LaunchURL: "https://elsewhere.test/"}
	external.Package = &catalog.PackageSpec{Image: "ghcr.io/x@" + aDigest, Port: 1}
	if err := catalog.ValidateManifest(external, ""); err == nil {
		t.Error("an external app carrying a package section was accepted")
	}
}

// What a package serves to anybody is what its manifest names, and a name may
// not step out of /public/.
func TestAPackageServesPubliclyOnlyWhatItDeclares(t *testing.T) {
	m := aPackage()
	m.Package.Public = []string{"/verify/", "/terms"}
	if err := catalog.ValidateManifest(m, ""); err != nil {
		t.Fatalf("a package declaring public paths was refused: %v", err)
	}
	for path, want := range map[string]bool{
		"/verify/":       true,
		"/verify/X1":     true,
		"/terms":         true,
		"/terms/x":       false,
		"/verifyX":       false,
		"/admin":         false,
		"/":              false,
		"/api/v1/verify": false,
	} {
		if got := m.Package.ServesPublicly(path); got != want {
			t.Errorf("ServesPublicly(%q) = %v, want %v", path, got, want)
		}
	}
	if (catalog.PackageSpec{}).ServesPublicly("/verify/") {
		t.Error("a package that declares nothing serves something publicly")
	}
	for _, path := range []string{"verify/", "/../ui/", "/a/./b", "//x", "/a b", "/x?y"} {
		bad := aPackage()
		bad.Package.Public = []string{path}
		if err := catalog.ValidateManifest(bad, ""); err == nil {
			t.Errorf("public path %q was accepted", path)
		}
	}
}

// The platform names a package's database roles and settings after its slug,
// and no two packages may arrive at one name.
func TestTwoPackagesNeverShareARoleOrASetting(t *testing.T) {
	entry := func(slug string, config ...string) catalog.CatalogApp {
		m := aPackage()
		m.ID = "mn.example." + slug
		spec := *m.Package
		spec.Config = config
		m.Package = &spec
		return catalog.CatalogApp{ID: m.ID, Slug: slug, Version: m.Version, Manifest: m}
	}
	if err := catalog.ValidateCatalog([]catalog.CatalogApp{entry("foo", "KEY"), entry("foo-bar", "KEY"), entry("tenant")}, ""); err != nil {
		t.Errorf("packages with names of their own were refused: %v", err)
	}
	for _, slug := range []string{"foo-tenant", "foo_tenant"} {
		if err := catalog.ValidateCatalog([]catalog.CatalogApp{entry(slug)}, ""); err == nil || !strings.Contains(err.Error(), slug) {
			t.Errorf("a package called %s was accepted, or refused without saying which: %v", slug, err)
		}
	}
	if err := catalog.ValidateCatalog([]catalog.CatalogApp{entry("foo", "BAR_KEY"), entry("foo-bar", "KEY")}, ""); err == nil {
		t.Error("two packages reading the one setting PKG_FOO_BAR_KEY were accepted")
	}
	// Only a package has a role: another kind of app may be called so.
	external := aManifest()
	if err := catalog.ValidateCatalog([]catalog.CatalogApp{{ID: external.ID, Slug: "foo-tenant", Version: external.Version, Manifest: external}}, ""); err != nil {
		t.Errorf("an app that is no package was held to a package's names: %v", err)
	}
}
