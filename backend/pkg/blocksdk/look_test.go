package blocksdk

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// The look is the block's own to serve: a page policy lets nothing in from elsewhere.
func TestTheLookIsServedAndNothingBesideIt(t *testing.T) {
	b := testBlock(t)
	css := want(t, call(b, "GET", "/look/look.css", "", ""), 200)
	if !strings.HasPrefix(css.Header().Get("Content-Type"), "text/css") || css.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("served as %v", css.Header())
	}
	again := httptest.NewRequest("GET", "/look/look.css", nil)
	again.Header.Set("If-None-Match", css.Header().Get("ETag"))
	rec := httptest.NewRecorder()
	b.Router.ServeHTTP(rec, again)
	want(t, rec, 304)
	fonts := want(t, call(b, "GET", "/look/fonts.css", "", ""), 200)
	for _, m := range regexp.MustCompile(`url\('([^']+)'\)`).FindAllStringSubmatch(fonts.Body.String(), -1) {
		want(t, call(b, "GET", "/look/"+m[1], "", ""), 200)
	}
	want(t, call(b, "GET", "/look/rings.svg", "", ""), 200)
	want(t, call(b, "GET", "/look/", "", ""), 404)
	if !strings.Contains(css.Body.String(), "[data-nexus-look='soft']") {
		t.Error("a tab cannot follow the look of the platform")
	}
	want(t, call(b, "GET", "/look/none.css", "", ""), 404)
}

// A block that does not know the platform still has pages, such as the portal.
func TestTheLookNeedsNoPlatform(t *testing.T) {
	b := testBlock(t)
	b.people = nil
	b.routes()
	want(t, call(b, "GET", "/look/look.css", "", ""), 200)
	want(t, call(b, "GET", "/config.json", "", ""), 404)
}
