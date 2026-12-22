package identity

import "testing"

func TestTheBindingPromptNamesTheActionAndMasksTheAddress(t *testing.T) {
	for _, tc := range []struct{ provider, email, want string }{
		{"Google", "batdorj@gmail.com", "Google бүртгэл холбох: ba***@gmail.com"},
		{"Google", "b@gmail.com", "Google бүртгэл холбох: b***@gmail.com"},
		{"Google", "Батдорж@мэйл.мн", "Google бүртгэл холбох: Ба***@мэйл.мн"},
		{"Google", "", "Google бүртгэл холбох"},
		{"Google", "not-an-address", "Google бүртгэл холбох"},
	} {
		if got := bindingDisplayText(tc.provider, tc.email); got != tc.want {
			t.Errorf("bindingDisplayText(%q, %q) = %q, want %q", tc.provider, tc.email, got, tc.want)
		}
	}
}
