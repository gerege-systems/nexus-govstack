package config

import (
	"slices"
	"testing"
)

func TestPlacesAreTheOnesAskedFor(t *testing.T) {
	for asked, want := range map[string][]string{
		"":                       {"assistant", "apps"},
		"nothing we know":        {"assistant", "apps"},
		"keys":                   {"keys"},
		"apps, assistant,apps, ": {"assistant", "apps"},
	} {
		t.Setenv("PLATFORM_PLACES", asked)
		if got := Places(); !slices.Equal(got, want) {
			t.Errorf("Places() of %q = %v, want %v", asked, got, want)
		}
	}
}
