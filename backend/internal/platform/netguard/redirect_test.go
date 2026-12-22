package netguard

import (
	"net/http"
	"net/url"
	"testing"
)

// A redirect from https to http is refused: the bearer token would follow it in the clear.
func TestARedirectDoesNotDowngradeToPlainHTTP(t *testing.T) {
	req := func(raw string) *http.Request {
		u, _ := url.Parse(raw)
		return &http.Request{URL: u}
	}
	via := []*http.Request{req("https://mcp.example.mn/mcp")}
	if noDowngrade(req("http://mcp.example.mn/mcp"), via) == nil {
		t.Error("https to http was followed")
	}
	if err := noDowngrade(req("https://other.example.mn/mcp"), via); err != nil {
		t.Errorf("https to https was refused: %v", err)
	}
	if err := noDowngrade(req("http://b.example.mn"), []*http.Request{req("http://a.example.mn")}); err != nil {
		t.Errorf("a plain http hop from http was refused: %v", err)
	}
}
