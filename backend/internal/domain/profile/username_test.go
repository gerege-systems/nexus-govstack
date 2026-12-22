package profile

import "testing"

// The shape migration 00122's CHECK holds the column to. No "@" is the rule
// that matters most: a username and an e-mail address share one sign-in field.
func TestNormalizeUsername(t *testing.T) {
	cases := []struct {
		typed, want string
		ok          bool
	}{
		{"  Bat.Erdene ", "bat.erdene", true},
		{"bat_01", "bat_01", true},
		{"ab", "ab", false},
		{"bat@example.mn", "bat@example.mn", false},
		{"-bat", "-bat", false},
		{"бат", "бат", false},
		{"a23456789012345678901234567890123", "a23456789012345678901234567890123", false},
	}
	for _, c := range cases {
		got, ok := NormalizeUsername(c.typed)
		if got != c.want || ok != c.ok {
			t.Errorf("NormalizeUsername(%q) = %q, %v; want %q, %v", c.typed, got, ok, c.want, c.ok)
		}
	}
}
