package nexus_test

import (
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func TestAFrameMustBeAPlainPathUnderItsOwnApp(t *testing.T) {
	const app = "mn.eproperty.unit_registry"
	if got := nexus.AppSlug(app); got != "unit-registry" {
		t.Fatalf("AppSlug(%q) = %q", app, got)
	}
	for frame, ok := range map[string]bool{
		"":                                      true,
		"/r/unit-registry/":                     true,
		"/r/unit-registry/list":                 true,
		"/r/unit-registry/units/new/":           true,
		"/r/unit-registry":                      false,
		"/r/other/list":                         false,
		"/r/unit-registry//evil.example/x":      false,
		"/r/unit-registry/../api/v1/x":          false,
		"/r/unit-registry/list?x=1":             false,
		"/r/unit-registry/list#top":             false,
		"/r/unit-registry/a\\b":                 false,
		"https://evil.example/r/unit-registry/": false,
	} {
		err := nexus.MenuDefinition{ID: "x", Frame: frame}.ValidateFrame(app)
		if (err == nil) != ok {
			t.Errorf("ValidateFrame(%q) = %v, want ok=%v", frame, err, ok)
		}
	}
	if err := (nexus.MenuDefinition{ID: "x", Frame: "/r/unit-registry/", ExternalURL: "https://a.example"}).ValidateFrame(app); err == nil {
		t.Error("a Frame beside an ExternalURL was accepted")
	}
}

func TestABadgeMustBeAnAPIPathOnThisSite(t *testing.T) {
	for badge, ok := range map[string]bool{
		"":                          true,
		"/api/v1/messenger/unread":  true,
		"/api/x":                    true,
		"https://x":                 false,
		"//x":                       false,
		"/r/x":                      false,
		"/api/x?y":                  false,
		"/api/x#y":                  false,
		"/api/../r/x":               false,
		"/api//x":                   false,
		"/api/":                     false,
		"/apix/y":                   false,
		"/api/v1/messenger/unread/": false,
	} {
		err := nexus.MenuDefinition{ID: "x", Badge: badge}.ValidateBadge()
		if (err == nil) != ok {
			t.Errorf("ValidateBadge(%q) = %v, want ok=%v", badge, err, ok)
		}
	}
}
