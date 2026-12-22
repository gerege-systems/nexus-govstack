package gateway

import "testing"

// The gateway's body is HTML: plain text keeps its lines and cannot inject markup; HTML goes as it is.
func TestHTMLBody(t *testing.T) {
	if got := htmlBody(Email{Body: "a <b>\nc"}); got != "a &lt;b&gt;<br>\nc" {
		t.Fatalf("plain: %q", got)
	}
	if got := htmlBody(Email{Body: "<p>x</p>", HTML: true}); got != "<p>x</p>" {
		t.Fatalf("html: %q", got)
	}
}
