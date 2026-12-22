package auth

import (
	"context"
	"strings"
	"testing"
)

// Built without accounts' guard, HandleLogin used to skip the derived-password
// check altogether. It now fails closed: a password of the derived shape is
// refused, a chosen one is not.
func TestWithoutTheGuardADerivedShapedPasswordIsRefused(t *testing.T) {
	h := New(Deps{})
	if h.legacy == nil {
		t.Fatal("no legacy-password guard: a derived e-ID password would sign in")
	}
	ctx := context.Background()
	if refused, err := h.legacy.RefuseLegacyEIDPassword(ctx, "u", "e@x", strings.Repeat("ab", 32)); err != nil || !refused {
		t.Errorf("a derived-shaped password was not refused: %v %v", refused, err)
	}
	if refused, _ := h.legacy.RefuseLegacyEIDPassword(ctx, "u", "e@x", "a password somebody chose"); refused {
		t.Error("a chosen password was refused")
	}
}
