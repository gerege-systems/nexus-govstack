package config

import (
	"slices"
	"testing"
)

func TestPlacesAreTheOnesAskedFor(t *testing.T) {
	for asked, want := range map[string][]string{
		"":                       {"assistant", "apps"},
		"nothing we know":        {"assistant", "apps"},
		"developer":              {"developer"},
		"keys":                   {"assistant", "apps"},
		"apps, assistant,apps, ": {"assistant", "apps"},
	} {
		t.Setenv("PLATFORM_PLACES", asked)
		if got := Places(); !slices.Equal(got, want) {
			t.Errorf("Places() of %q = %v, want %v", asked, got, want)
		}
	}
}

func TestTheDocumentsAreAnAddressOrAPath(t *testing.T) {
	for set, want := range map[string]string{
		"":                             "",
		"/docs/":                       "/docs/",
		" https://docs.example.mn/ ":   "https://docs.example.mn/",
		"//elsewhere.example":          "",
		"javascript:alert(1)":          "",
		"http://plain.example.mn/docs": "",
	} {
		t.Setenv("DOCS_URL", set)
		if got := DocsURL(); got != want {
			t.Errorf("DocsURL() of %q = %q, want %q", set, got, want)
		}
	}
}
