package accounts

import "testing"

// The address an e-ID account is known by, and which addresses this platform may
// rewrite.

func TestGeIDEmailIsTheNumberAtTheGeregeDomain(t *testing.T) {
	if got := GeIDEmail(10000001); got != "10000001@gemail.com" {
		t.Fatalf("GeIDEmail = %q", got)
	}
}

func TestOnlyAnInventedAddressMayBeRewritten(t *testing.T) {
	for _, invented := range []string{
		"eid+3854e516490de4f6184ac3af2d8cc8b8@identity.invalid",
		"EID+3854E516490DE4F6184AC3AF2D8CC8B8@IDENTITY.INVALID",
	} {
		if !isInventedAddress(invented) {
			t.Errorf("%q should be rewritable: this platform made it up", invented)
		}
	}
	// A citizen who signed up with a mailbox of their own and later linked
	// their e-ID keeps the address they chose. Renaming them because of how they
	// signed in is the bug this guards against.
	for _, theirs := range []string{
		"someone@gmail.com",
		"admin@example.com",
		"person@identity.invalid.example.mn",
		// gemail.com is a real public domain: an address there may be a
		// mailbox somebody owns.
		"10000001@gemail.com",
	} {
		if isInventedAddress(theirs) {
			t.Errorf("%q is the person's own address and must not be rewritten", theirs)
		}
	}
}
