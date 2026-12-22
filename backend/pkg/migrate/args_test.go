package migrate

import "testing"

func TestValidateArgs(t *testing.T) {
	for _, tc := range []struct {
		command string
		args    []string
		ok      bool
	}{
		{"up", nil, true},
		{"version", nil, true},
		{"version", []string{"5"}, false},
		{"down-to", []string{"87"}, true},
		{"down-to", []string{"0"}, true},
		{"down-to", nil, false},
		{"down-to", []string{"-1"}, false},
		{"down-to", []string{"latest"}, false},
		{"down-to", []string{"1", "2"}, false},
		{"status", nil, true},
	} {
		err := validateArgs(tc.command, tc.args)
		if (err == nil) != tc.ok {
			t.Errorf("validateArgs(%q, %v) = %v, want ok=%v", tc.command, tc.args, err, tc.ok)
		}
	}
}
