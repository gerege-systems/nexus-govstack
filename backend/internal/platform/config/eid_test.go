package config

import "testing"

func TestEIDProvider(t *testing.T) {
	cases := []struct {
		value, wantID, wantName, wantBase string
	}{
		{"", "eidmongolia", "e-ID Mongolia", "https://rp.eidmongolia.mn"},
		{"eidmongolia", "eidmongolia", "e-ID Mongolia", "https://rp.eidmongolia.mn"},
		{" eID_Mongolia ", "eidmongolia", "e-ID Mongolia", "https://rp.eidmongolia.mn"},
		{"eid-mongolia", "eidmongolia", "e-ID Mongolia", "https://rp.eidmongolia.mn"},
		// Unknown falls back to the default rather than stopping the platform.
		{"somebody-else", "eidmongolia", "e-ID Mongolia", "https://rp.eidmongolia.mn"},
		// Gerege ID (ca.gerege.mn) was retired on 2026-09-25; a deployment
		// still carrying EID_PROVIDER=gerege must not be sent to a dead CA.
		{"gerege", "eidmongolia", "e-ID Mongolia", "https://rp.eidmongolia.mn"},
		{"Gerege-ID", "eidmongolia", "e-ID Mongolia", "https://rp.eidmongolia.mn"},
	}
	for _, c := range cases {
		t.Setenv("EID_PROVIDER", c.value)
		t.Setenv("EID_BASE_URL", "")
		got := EID()
		if got.ID != c.wantID || got.Name != c.wantName || got.BaseURL != c.wantBase {
			t.Errorf("EID_PROVIDER=%q: got %+v", c.value, got)
		}
		if base := EIDBaseURL(); base != c.wantBase {
			t.Errorf("EID_PROVIDER=%q: EIDBaseURL() = %q, want %q", c.value, base, c.wantBase)
		}
	}
}

func TestEIDBaseURLOverride(t *testing.T) {
	t.Setenv("EID_PROVIDER", "eidmongolia")
	t.Setenv("EID_BASE_URL", "https://staging.example/v3")
	if base := EIDBaseURL(); base != "https://staging.example/v3" {
		t.Fatalf("EID_BASE_URL should win over the provider's address, got %q", base)
	}
	// The name still follows the provider: an override moves the address, not
	// which CA the citizen is told about.
	if name := EID().Name; name != "e-ID Mongolia" {
		t.Fatalf("name = %q", name)
	}
}
