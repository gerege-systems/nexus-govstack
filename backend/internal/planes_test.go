package internal_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two layers under internal/: domain (the features, each running as the
// workspace's PostgreSQL role) and platform, the floor they stand on. The
// floor imports no feature, so everything built on it stays free to be used
// by any of them. Composition lives in internal/server and cmd/.

const modulePrefix = "github.com/gerege-systems/nexus-govstack/backend"

// There is no operator console. The deployment is administered from inside
// the workspace by people with registry.users.is_admin (internal/domain/admin),
// signed in the same way as everybody else.
func TestThereIsNoConsole(t *testing.T) {
	if _, err := os.Stat("console"); err == nil {
		t.Fatal("internal/console exists again; administration belongs in internal/domain/admin")
	}
}

func TestPlatformImportsNoFeature(t *testing.T) {
	pkgs := planePackages(t, "platform")
	if len(pkgs) == 0 {
		t.Fatal("internal/platform has no packages")
	}
	for _, pkg := range pkgs {
		for _, imported := range nonTestImports(t, pkg) {
			if inPlane(imported, "domain") {
				t.Errorf("%s imports %s: the platform is what every feature stands on, so a "+
					"platform package must not pick one", short(pkg), short(imported))
			}
		}
	}
}

// What the platform floor still takes from the public SDK, and why. The floor
// sits under the SDK; wiring belongs in internal/server. An entry may be
// removed; adding one is a decision a reviewer sees.
var platformSDKImports = map[string]string{
	"platform/config":    "nexus.EIDTransport / EIDClientCertFiles in the e-ID config, and the mock rail's request locale",
	"platform/dbguard":   "the request's workspace and user from nexus context keys, to set the session role",
	"platform/flags":     "flags are read per workspace (nexus.WorkspaceID) and swept by a nexus.JobRunner",
	"platform/httpx":     "httpx answers through nexus.JSON / nexus.Error, the one wire shape",
	"platform/telemetry": "log and error fields carry nexus.WorkspaceID",
	"platform/security":  "nexus.PageServer and catalog.IsValidSlug in the page middleware",
	"platform/catalog":   "fetches and verifies pkg/catalog manifests: the model is the SDK's, the transport is ours",
}

func TestThePlatformFloorImportsTheSDKOnlyWhereListed(t *testing.T) {
	sdk := func(imported string) bool {
		return imported == modulePrefix+"/pkg/nexus" || imported == modulePrefix+"/pkg/catalog"
	}
	listed := func(pkg string) string {
		rel := strings.TrimPrefix(short(pkg), "internal/")
		for key := range platformSDKImports {
			if rel == key || strings.HasPrefix(rel, key+"/") {
				return key
			}
		}
		return ""
	}
	stillImports := map[string]bool{}
	for _, pkg := range planePackages(t, "platform") {
		for _, imported := range nonTestImports(t, pkg) {
			if !sdk(imported) {
				continue
			}
			if key := listed(pkg); key != "" {
				stillImports[key] = true
				continue
			}
			t.Errorf("%s imports %s.\nThe platform floor sits under the SDK. If this is wiring, it "+
				"belongs in internal/server; if it truly reads what pkg/nexus defines, list it in "+
				"platformSDKImports with the reason.", short(pkg), short(imported))
		}
	}
	for key := range platformSDKImports {
		if !stillImports[key] {
			t.Errorf("platformSDKImports lists %s, which no longer imports the SDK; delete the entry", key)
		}
	}
}

// planePackages lists the import paths of internal/<plane> and every package under it.
func planePackages(t *testing.T, plane string) []string {
	t.Helper()
	var pkgs []string
	err := filepath.WalkDir(plane, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err //nolint:wrapcheck // walk errors are reported as they are
		}
		if !entry.IsDir() {
			return nil
		}
		if entry.Name() == "testdata" {
			return filepath.SkipDir
		}
		if files, _ := filepath.Glob(filepath.Join(path, "*.go")); len(files) > 0 {
			pkgs = append(pkgs, modulePrefix+"/internal/"+filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/%s: %v", plane, err)
	}
	return pkgs
}

// inPlane reports whether importPath is the plane's root package or any package under it.
func inPlane(importPath, plane string) bool {
	root := modulePrefix + "/internal/" + plane
	return importPath == root || strings.HasPrefix(importPath, root+"/")
}

func short(importPath string) string { return strings.TrimPrefix(importPath, modulePrefix+"/") }
