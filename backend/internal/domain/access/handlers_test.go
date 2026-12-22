package access

import (
	"strings"
	"testing"
)

func TestRoleCodeValidation(t *testing.T) {
	valid := []string{"admin", "sales_manager", "inventory.read"}
	invalid := []string{"A", "Admin", " has-space", "x/owner", "-admin"}
	for _, v := range valid {
		if !roleCodePattern.MatchString(v) {
			t.Errorf("expected %q valid", v)
		}
	}
	for _, v := range invalid {
		if roleCodePattern.MatchString(v) {
			t.Errorf("expected %q invalid", v)
		}
	}
}

// A name or description wider than its column is the caller's 400, counted in
// characters as varchar counts them: 255 Cyrillic letters are 510 bytes and fit.
func TestRoleTextIsBoundedByItsColumns(t *testing.T) {
	if !roleTextFits(strings.Repeat("Ө", maxRoleName), strings.Repeat("ү", maxRoleDescription)) {
		t.Error("text exactly as wide as the columns was refused")
	}
	if roleTextFits(strings.Repeat("a", maxRoleName+1), "") {
		t.Error("a name one character too long was accepted")
	}
	if roleTextFits("admin", strings.Repeat("a", maxRoleDescription+1)) {
		t.Error("a description one character too long was accepted")
	}
}
