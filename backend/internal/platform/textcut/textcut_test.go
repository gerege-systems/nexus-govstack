package textcut

import (
	"testing"
)

func TestRunesCountsCharactersNotBytes(t *testing.T) {
	if got := Runes("Сайн", 3); got != "Сай" {
		t.Errorf("Runes(Сайн, 3) = %q, want Сай", got)
	}
	if got := Runes("abc", 5); got != "abc" {
		t.Errorf("Runes under the limit changed the string: %q", got)
	}
}
