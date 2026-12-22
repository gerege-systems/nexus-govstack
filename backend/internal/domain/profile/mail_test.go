package profile

import (
	"strings"
	"testing"
)

// The code is the first six digits in the letter, and what the person typed is escaped.
func TestCodeLetter(t *testing.T) {
	got := codeLetter("Nexus", "a<b>@x.mn", "042917", 10)
	if sixDigits.FindString(got) != "042917" {
		t.Fatalf("first six digits are %q, want the code", sixDigits.FindString(got))
	}
	if strings.Contains(got, "a<b>") || !strings.Contains(got, "a&lt;b&gt;@x.mn") {
		t.Fatal("the address is not escaped")
	}
}
