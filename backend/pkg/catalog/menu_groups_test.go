package catalog_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// A manifest's menu groups are the app's to name, and named for what is in
// them; a manifest that declares none still loads (docs/MODULES.md).
func TestAManifestNamesItsMenuGroups(t *testing.T) {
	cases := []struct {
		name, menus, refuses string
	}{
		{"no groups, as manifests were", `[{"id": "a", "label": "A", "path": "/a"}]`, ""},
		{"named groups", `[{"id": "work", "label": "Contracts", "labels": {"mn": "Гэрээ"}}, {"id": "a", "parent_id": "work", "label": "A", "path": "/a"}]`, ""},
		{"a group without a name", `[{"id": "work", "label": " "}]`, "has no label"},
		{"the old placeholder", `[{"id": "work", "label": "Modules"}]`, "name it for what is in it"},
		{"the placeholder in Mongolian", `[{"id": "work", "label": "Work", "labels": {"mn": "Модуль"}}]`, "name it for what is in it"},
		{"another app's group", `[{"id": "a", "parent_id": "platform_modules", "label": "A", "path": "/a"}]`, "not one of this app's groups"},
	}
	for _, c := range cases {
		m := catalog.Manifest{ID: "mn.test.app", Name: "App", Version: "1.0.0"}
		if err := json.Unmarshal([]byte(c.menus), &m.Menus); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		err := catalog.ValidateManifest(m, "")
		switch {
		case c.refuses == "" && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.refuses != "" && (err == nil || !strings.Contains(err.Error(), c.refuses)):
			t.Errorf("%s: got %v, want it refused with %q", c.name, err, c.refuses)
		}
	}
}
