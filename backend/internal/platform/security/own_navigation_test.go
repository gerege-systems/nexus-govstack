package security

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A GET that begins something for the signed-in person is answered only when a
// page of this deployment asked for it.
func TestOwnNavigation(t *testing.T) {
	t.Setenv("ALLOWED_ORIGINS", "https://nexus.example, https://app.nexus.example")
	for _, tc := range []struct {
		name, fetchSite, referer string
		want                     bool
	}{
		{"a page of ours", "same-origin", "", true},
		{"a page of ours, header in other case", "Same-Origin", "", true},
		{"a link on another site", "cross-site", "", false},
		{"another site, whatever the Referer says", "cross-site", "https://nexus.example/profile", false},
		{"an address typed, pasted or opened by an app", "none", "", false},
		{"opened by an app, whatever the Referer says", "none", "https://nexus.example/profile", false},
		{"same-site from an origin on the list", "same-site", "https://app.nexus.example/profile", true},
		{"same-site from a neighbouring product", "same-site", "https://other.nexus.example/", false},
		{"same-site with no Referer", "same-site", "", false},
		{"an old browser from our own page", "", "https://nexus.example/profile", true},
		{"an old browser from the host it was sent to", "", "https://api.nexus.example/docs", true},
		{"an old browser from another site", "", "https://elsewhere.example/", false},
		{"an old browser from a look-alike host", "", "https://nexus.example.elsewhere.example/", false},
		{"no evidence at all", "", "", false},
		{"a Referer that is not an address", "", "nexus.example", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "https://api.nexus.example/api/v1/auth/google/link", nil)
			if tc.fetchSite != "" {
				r.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			if tc.referer != "" {
				r.Header.Set("Referer", tc.referer)
			}
			if got := OwnNavigation(r); got != tc.want {
				t.Fatalf("OwnNavigation = %v, want %v", got, tc.want)
			}
		})
	}
}
