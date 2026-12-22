package ai

import (
	"errors"
	"testing"
)

// A failed model call reaches the person as a reason they can act on, not the provider's words.
func TestAFailedModelCallIsNamedForTheUser(t *testing.T) {
	for _, c := range []struct{ err, code string }{
		{`openai: status 403: {"error":{"message":"Үлдэгдэл хүрэлцэхгүй байна (үлдэгдэл: ₮0.00)","code":"insufficient_quota"}}`, "ai_balance"},
		{`openai: status 402: payment required`, "ai_balance"},
		{`openai: status 401: {"error":{"message":"Invalid token"}}`, "ai_key"},
		{`openai: status 403: forbidden`, "ai_key"},
		{`openai: status 429: slow down`, "ai_busy"},
		{`dial tcp: i/o timeout`, "ai_unavailable"},
	} {
		if code, message := reason(errors.New(c.err)); code != c.code || message == "" {
			t.Errorf("reason(%q) = %q; want %q", c.err, code, c.code)
		}
	}
}
