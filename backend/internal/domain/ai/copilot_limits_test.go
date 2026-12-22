package ai

import (
	"strconv"
	"strings"
	"testing"
)

// Audit №34: the client-supplied history is bounded in entries and in length.
func TestHistoryIsCappedToTheLastEntries(t *testing.T) {
	history := make([]ChatMessage, 0, 50)
	for i := 0; i < 50; i++ {
		history = append(history, ChatMessage{Role: "user", Text: "m" + strconv.Itoa(i)})
	}
	history = append(history, ChatMessage{Role: "model", Text: strings.Repeat("ө", maxEntryRunes+500)})

	got := historyContents(history, true)
	if len(got) != maxHistory {
		t.Fatalf("got %d history entries, want %d", len(got), maxHistory)
	}
	if first := got[0].Parts[0].Text; first != "m"+strconv.Itoa(51-maxHistory) {
		t.Fatalf("the oldest kept entry is %q; the cap must keep the most recent ones", first)
	}
	if n := len([]rune(got[len(got)-1].Parts[0].Text)); n != maxEntryRunes {
		t.Fatalf("an entry of %d runes reached the model, want at most %d", n, maxEntryRunes)
	}
}

func TestEscapeLikeNeutralisesWildcards(t *testing.T) {
	cases := map[string]string{
		"100%":      `100\%`,
		"a_b":       `a\_b`,
		`c:\path`:   `c:\\path`,
		`\%`:        `\\\%`,
		"энгийн үг": "энгийн үг",
	}
	for in, want := range cases {
		if got := escapeLike(in); got != want {
			t.Errorf("escapeLike(%q) = %q, want %q", in, got, want)
		}
	}
}
