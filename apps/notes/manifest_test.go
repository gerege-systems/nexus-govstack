package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// The manifest is what a platform syncs: it has to pass the platform's own
// check, tools on the app's own host included.
func TestTheManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m catalog.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateManifest(m, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if m.External.MCPURL == "" || m.External.Embed != "iframe" {
		t.Error("Notes opens as a tab and offers the assistant tools")
	}
}
