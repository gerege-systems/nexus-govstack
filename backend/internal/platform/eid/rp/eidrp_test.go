package rp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// What the person block means, asked of the decoder rather than of e-ID.
//
// The three names are the part worth pinning: firstName is the citizen's own
// name and lastName is the patronymic, and a decoder that swapped them would
// produce something that reads correctly in English and is visibly wrong to
// anybody Mongolian.

func serve(t *testing.T, path string, answer any) Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			t.Errorf("asked for %s, expected %s", r.URL.Path, path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer rp_sk_test" {
			t.Errorf("authorization header is %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(server.Close)
	return NewClient(server.URL, "rp-uuid", "Gerege Nexus", "rp_sk_test", "")
}

func TestACompletedSessionCarriesTheWholeUserBlock(t *testing.T) {
	client := serve(t, "/session/s-1", map[string]any{
		"state":  "COMPLETE",
		"result": map[string]any{"endResult": "OK", "documentNumber": "DOC-1"},
		"cert":   map[string]any{"certificateLevel": "ADVANCED"},
		"person": map[string]any{
			"firstName": "Болд", "lastName": "Дорж", "familyName": "Боржигин",
			"firstNameEn": "BOLD", "lastNameEn": "DORJ",
			"civilId": "100000000017", "regNo": "ТТ90010111",
			"birthDate": "1990-01-01", "gender": "M", "geID": 10000001, "nationality": " mng ",
		},
	})

	result, err := client.Session(context.Background(), "s-1", 25000)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if result.State != StateComplete || result.Identity == nil {
		t.Fatalf("state is %q with identity %v", result.State, result.Identity)
	}
	id := result.Identity
	switch {
	case id.FirstName != "Болд":
		t.Errorf("FirstName is %q — the citizen's own name is firstName", id.FirstName)
	case id.LastName != "Дорж":
		t.Errorf("LastName is %q — the patronymic is lastName", id.LastName)
	case id.FamilyName != "Боржигин":
		t.Errorf("FamilyName is %q — the clan name is familyName", id.FamilyName)
	case id.FirstNameEn != "BOLD" || id.LastNameEn != "DORJ":
		t.Errorf("the Latin names are %q / %q", id.FirstNameEn, id.LastNameEn)
	case id.BirthDate != "1990-01-01":
		t.Errorf("BirthDate is %q — a date, with no clock", id.BirthDate)
	case id.Gender != "M":
		t.Errorf("Gender is %q", id.Gender)
	case id.GeID != 10000001:
		t.Errorf("GeID is %d", id.GeID)
	case id.Nationality != "MNG":
		t.Errorf("Nationality is %q — ISO 3166-1 alpha-3, upper case", id.Nationality)
	case id.CivilID != "100000000017" || id.NationalID != "ТТ90010111":
		t.Errorf("the identifiers are %q / %q", id.CivilID, id.NationalID)
	case id.DocumentNumber != "DOC-1" || id.KYCLevel != "ADVANCED":
		t.Errorf("document %q, level %q", id.DocumentNumber, id.KYCLevel)
	}
}

// A deployment pointed at an e-ID that has not been upgraded yet still knows
// the citizen's name. Losing every name on the day one side moves would be a
// worse failure than the naming confusion this replaced.
func TestTheOlderUserBlockStillYieldsAName(t *testing.T) {
	client := serve(t, "/session/s-2", map[string]any{
		"state":  "COMPLETE",
		"result": map[string]any{"endResult": "OK"},
		"person": map[string]any{
			"givenName": "Болд", "surname": "Дорж",
			"civilId": "100000000017", "regNo": "ТТ90010111",
		},
	})
	result, err := client.Session(context.Background(), "s-2", 25000)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if result.Identity.FirstName != "Болд" || result.Identity.LastName != "Дорж" {
		t.Fatalf("the older block was not read: %+v", result.Identity)
	}
	// And nothing is invented for the fields it does not carry.
	if result.Identity.GeID != 0 || result.Identity.BirthDate != "" {
		t.Errorf("fields the older block does not carry were filled: %+v", result.Identity)
	}
}

// COMPLETE says the session ended. Whether the citizen approved is endResult's
// to say, and reading only the state would sign in somebody who refused.
func TestTheTerminalResultDecidesTheState(t *testing.T) {
	for endResult, want := range map[string]string{
		"OK":                     StateComplete,
		"TIMEOUT":                StateExpired,
		"USER_REFUSED":           StateRefused,
		"USER_REFUSED_VC_CHOICE": StateRefused,
		"WRONG_VC":               StateRefused,
		"DOCUMENT_UNUSABLE":      StateRefused,
	} {
		client := serve(t, "/session/s-3", map[string]any{
			"state":  "COMPLETE",
			"result": map[string]any{"endResult": endResult},
			"person": map[string]any{"firstName": "Иргэн", "regNo": "АА00112233"},
		})
		result, err := client.Session(context.Background(), "s-3", 1000)
		if err != nil {
			t.Fatalf("%s: %v", endResult, err)
		}
		if result.State != want {
			t.Errorf("endResult %s became %s, want %s", endResult, result.State, want)
		}
	}
}

// A session e-ID no longer holds is over, not broken. Reported as a failure it
// became a 502 on the citizen's sign-in card, once per check.
func TestSessionTreatsNotFoundAsExpired(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "rp-uuid", "", "rp_sk_test", "")

	result, err := client.Session(context.Background(), "s-gone", 1000)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if result.State != StateExpired {
		t.Fatalf("state is %s, want %s", result.State, StateExpired)
	}
}

// A citizen who represents nobody is an answer, not a failure.
func TestRepresentationsTreatsNotFoundAsNone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "rp-uuid", "", "rp_sk_test", "")

	reps, err := client.Representations(context.Background(), "PNOMN-100000000017")
	if err != nil {
		t.Fatalf("representations: %v", err)
	}
	if len(reps) != 0 {
		t.Fatalf("expected none, got %d", len(reps))
	}
}

// The initiate body, which is the part that fails quietly.
//
// Authentication's challenge field is `rpChallenge`. Sending signing's
// `digest`/`hashType` instead leaves the server with an empty challenge, and
// what the citizen then sees is their approval failing inside the e-ID app with
// a message about processing — nowhere near the mistake.
func TestTheInitiateBodyCarriesTheAuthenticationChallenge(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/authentication/notification/etsi/PNOMN-100000000017" {
			t.Errorf("initiate went to %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sessionID": "s-9",
			"vc":        map[string]any{"type": "alphaNumeric4", "value": "0489"},
		})
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "rp-uuid", "Gerege Nexus", "rp_sk_test", "")

	started, err := client.Initiate(context.Background(), "100000000017", "Нэвтрэх", "gerege-nexus://auth")
	if err != nil {
		t.Fatalf("initiate: %v", err)
	}
	if started.SessionID != "s-9" || started.VerificationCode != "0489" {
		t.Fatalf("the answer was not read: %+v", started)
	}
	if challenge, _ := body["rpChallenge"].(string); challenge == "" {
		t.Error("rpChallenge is empty; the citizen's approval would fail inside the app")
	}
	if _, wrong := body["digest"]; wrong {
		t.Error("the signing challenge was sent to an authentication endpoint")
	}
	if body["signatureProtocol"] != "ACSP_V2" || body["certificateLevel"] != "ADVANCED" {
		t.Errorf("protocol %v, level %v", body["signatureProtocol"], body["certificateLevel"])
	}
	if body["initialCallbackUrl"] != "gerege-nexus://auth" {
		t.Errorf("native callback was not passed to e-ID: %v", body["initialCallbackUrl"])
	}
	// The text the e-ID app shows, capped at sixty characters by the protocol —
	// sent as the v3 base64 string of the JSON list, which is what the CA
	// hashes into the signed payload (verify.go rebuilds it from the same string).
	encoded, _ := body["interactions"].(string)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("interactions is not a base64 string: %v", body["interactions"])
	}
	var interactions []map[string]any
	if json.Unmarshal(raw, &interactions) != nil || len(interactions) != 1 {
		t.Fatalf("interactions: %s", raw)
	}
	if first := interactions[0]; first["type"] != "displayTextAndPIN" || first["displayText60"] != "Нэвтрэх" {
		t.Errorf("the approval screen would show %v", first)
	}
}

func TestUserPKIAddressesTheCARouteAndPassesTheAnswerThrough(t *testing.T) {
	var gotPath, gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.RequestURI(), r.Header.Get("Authorization")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"no PKI_READ"}`))
	}))
	defer server.Close()
	c := NewClient(server.URL, "rp-uuid", "Gerege Nexus", "rp_sk_test", "")

	body, status, err := c.UserPKI(context.Background(), "activity", "PNOMN-AA00112233", "flow=SIGNATURE&limit=5")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/rp/activity/etsi/PNOMN-AA00112233?flow=SIGNATURE&limit=5" || gotAuth != "Bearer rp_sk_test" {
		t.Fatalf("asked %s with %q", gotPath, gotAuth)
	}
	if status != http.StatusForbidden || string(body) != `{"error":"no PKI_READ"}` {
		t.Fatalf("answer not passed through: %d %s", status, body)
	}
	if _, _, err := c.UserPKI(context.Background(), "secrets", "PNOMN-X", ""); err == nil {
		t.Fatal("an unknown resource must not reach the CA")
	}
}

func TestTheQRCarriesTheSessionAndItsVerificationCode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/authentication/device-link/anonymous" {
			t.Errorf("QR initiate went to %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sessionID": "s-qr", "sessionToken": "tok",
			"vc": map[string]any{"type": "alphaNumeric4", "value": "7310"},
		})
	}))
	t.Cleanup(server.Close)
	client := NewClient(server.URL, "rp-uuid", "Gerege Nexus", "rp_sk_test", "")

	started, err := client.QRInitiate(context.Background(), "Нэвтрэх", "", "")
	if err != nil {
		t.Fatalf("QR initiate: %v", err)
	}
	// The QR code is the device link: a phone camera opens it like any link,
	// and the e-ID app's scanner still finds `sessionId=` and then `&vc=`. No
	// deviceLinkBase in the answer: the CA's own /dl page.
	const want = "https://ca.eidmongolia.mn/dl?sessionId=s-qr&vc=7310"
	if started.DeviceLinkURL != want || started.DeviceLink != want {
		t.Fatalf("QR payload %q, same-device link %q", started.DeviceLinkURL, started.DeviceLink)
	}
}

// The same-device link is the CA's https page, never the app's scheme and
// never a base the CA answer could point anywhere else.
func TestTheSameDeviceLinkIsTheCAsHTTPSPage(t *testing.T) {
	const fallback = "https://ca.eidmongolia.mn/dl?sessionId=s+1%2F2&vc=0489"
	for base, want := range map[string]string{
		"https://ca.eidmongolia.mn/dl":      fallback,
		" https://staging.example.mn/dl ":   "https://staging.example.mn/dl?sessionId=s+1%2F2&vc=0489",
		"":                                  fallback,
		"eidmongolia://approve":             fallback,
		"http://ca.eidmongolia.mn/dl":       fallback,
		"/dl":                               fallback,
		"https://user@evil.example/dl":      fallback,
		"javascript:alert(1)":               fallback,
		"https://ca.eidmongolia.mn/dl#frag": fallback,
		"https://ca.eidmongolia.mn/dl?a=1&vc=9&sessionId=other": "https://ca.eidmongolia.mn/dl?sessionId=s+1%2F2&vc=0489&a=1",
		"https://ca.eidmongolia.mn/dl?x=1":                      "https://ca.eidmongolia.mn/dl?sessionId=s+1%2F2&vc=0489&x=1",
	} {
		if got := SameDeviceLink(base, "s 1/2", "0489"); got != want {
			t.Errorf("base %q → %q, want %q", base, got, want)
		}
	}
	if got := SameDeviceLink("", "s-1", ""); got != "https://ca.eidmongolia.mn/dl?sessionId=s-1" {
		t.Errorf("a session without a code: %q", got)
	}
	// The base the CA names is the one used.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sessionID": "s-dl", "vc": "7310", "deviceLinkBase": "https://ca.example.mn/dl",
		})
	}))
	t.Cleanup(server.Close)
	started, err := NewClient(server.URL, "rp-uuid", "Gerege Nexus", "rp_sk_test", "").
		QRInitiate(context.Background(), "Нэвтрэх", "https://nexus.gerege.net/auth/eid/callback", "")
	if err != nil {
		t.Fatal(err)
	}
	if started.DeviceLink != "https://ca.example.mn/dl?sessionId=s-dl&vc=7310" || started.DeviceLinkURL != started.DeviceLink {
		t.Fatalf("link %q, QR %q", started.DeviceLink, started.DeviceLinkURL)
	}
}

// An unknown resource is the caller's mistake, recognisable as such, so the
// profile can answer 404 rather than "the CA is unreachable".
func TestAnUnknownUserResourceIsRecognisable(t *testing.T) {
	c := NewClient("http://127.0.0.1:1", "rp-uuid", "Gerege Nexus", "", "")
	if _, _, err := c.UserPKI(context.Background(), "secrets", "PNOMN-X", ""); !errors.Is(err, ErrUnknownUserResource) {
		t.Fatalf("an unknown resource failed as %v", err)
	}
}
