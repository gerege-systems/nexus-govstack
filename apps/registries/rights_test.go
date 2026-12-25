package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"rsc.io/qr"
)

// consentBlock answers as the Consent block does. A person's id there is
// their number with "i-" before it.
func (w *world) consentBlock(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	record := func(id string) map[string]any {
		f := strings.Fields(w.agreed[id])
		return map[string]any{"id": id, "optIn": true, "dataAgreement": map[string]any{"id": f[0]}, "individual": map[string]any{"id": "i-" + f[1]}}
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/service/verification/consent-record/"), "/")
	switch {
	case r.Header.Get("Authorization") != "Bearer blk_y":
		rw.WriteHeader(http.StatusUnauthorized)
	case r.URL.Path == "/service/individual/":
		var body struct {
			Individual struct{ ExternalID, ExternalIDType string }
		}
		raw, _ := io.ReadAll(r.Body)
		if json.Unmarshal(raw, &body) != nil || body.Individual.ExternalIDType != "civil" {
			rw.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"individual": map[string]any{"id": "i-" + body.Individual.ExternalID}})
	case r.URL.Path == "/service/verification/consent-records/":
		all := []any{}
		for id, what := range w.agreed {
			f := strings.Fields(what)
			if len(f) == 2 && f[0] == r.URL.Query().Get("dataAgreementId") && "i-"+f[1] == r.Header.Get("X-ConsentBB-IndividualId") {
				all = append(all, record(id))
			}
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"consentRecords": all})
	case w.agreed[id] != "":
		_ = json.NewEncoder(rw).Encode(map[string]any{"consentRecord": record(id)})
	default:
		rw.WriteHeader(http.StatusNotFound)
	}
}

func (w *world) agree(id, what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.agreed[id] = what
}

// provision makes a person and, by name, the groups that they are in.
func (w *world) provision(user, external string, groups ...string) (id string, in []string) {
	w.t.Helper()
	_, key := w.Key(permPeople)
	id = w.scim(key, "/scim/v2/Users", fmt.Sprintf(`{"userName":%q,"externalId":%q}`, user, external)).str("id")
	for _, name := range groups {
		var found object
		if err := json.Unmarshal(w.as(key, nil, 200, "GET", "/scim/v2/Groups?filter=displayName%20eq%20%22"+name+"%22", "").Body.Bytes(), &found); err != nil {
			w.t.Fatal(err)
		}
		group := found.str("Resources", 0, "id")
		if group == "" {
			group = w.scim(key, "/scim/v2/Groups", fmt.Sprintf(`{"displayName":%q}`, name)).str("id")
		}
		w.as(key, nil, 200, "PATCH", "/scim/v2/Groups/"+group, `{"Operations":[{"op":"add","path":"members","value":[{"value":"`+id+`"}]}]}`)
		in = append(in, group)
	}
	return id, in
}

func (w *world) scim(key, path, body string) object {
	w.t.Helper()
	return w.read(w.as(key, nil, 201, "POST", path, body))
}

func (w *world) grant(subject, body string) {
	w.t.Helper()
	w.do(200, "PUT", "/v1/databases/births/grants/"+subject, body)
}

const (
	readBat  = `{"query":{"content":{"Name":"Bat"}}}`
	readBold = `{"query":{"content":{"Name":"Bold"}}}`
)

func TestARoleIsGivenForManyDatabases(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", `,"District":"North"`)
	w.do(400, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["*"]}`)
	w.do(400, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["manage"]}`)
	w.do(200, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["data-list","data-read"],"personal":"mask"}`)
	w.do(404, "PUT", "/v1/databases/births/grants/"+subjectPeople, `{"role":"other"}`)
	w.do(400, "PUT", "/v1/databases/births/grants/"+subjectPeople, `{"role":"clerk","services":["data-list"]}`)
	w.do(400, "PUT", "/v1/databases/births/grants/"+subjectAnyone, `{"role":"clerk"}`)
	key := w.client(`{"role":"clerk"}`)
	if o := w.read(w.as(key, nil, 200, "GET", births, "")); o.str("results", 0, "Name") != "••••" || o.str("results", 0, "Mother") != "••••01" || o.str("results", 0, "District") != "North" {
		t.Errorf("a clerk sees %v", o)
	}
	w.as(key, nil, 400, "POST", births+"/read", readBat) // the name is not theirs to look for
	w.as(key, nil, 403, "POST", births+"/create", `{"write":{"content":{}}}`)
	// What is changed about the role is so everywhere.
	w.do(200, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["data-list","data-exists"],"personal":"hide"}`)
	if o := w.read(w.as(key, nil, 200, "GET", births, "")); o.get("results", 0, "Name") != nil || o.str("results", 0, "District") != "North" {
		t.Errorf("a clerk now sees %v", o)
	}
	w.as(key, nil, 200, "POST", births+"/exists", `{"District":"North"}`)
	if o := w.do(200, "GET", "/v1/databases/births/grants", ""); o.str("grants", 1, "role") != "clerk" && o.str("grants", 0, "role") != "clerk" {
		t.Errorf("the grants are %v", o)
	}
	// Not for a system that does not manage where it is used.
	w.as(key, nil, 403, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["data-delete"]}`)
	w.do(409, "DELETE", "/v1/roles/clerk", "")
	// The release before does not know roles, and lets nobody in by one.
	if w.count(`SELECT count(*) FROM grants WHERE role = 'clerk' AND services <> '{}'`) != 0 {
		t.Error("a grant with a role has services that the release before would take for all there is to it")
	}
	id := w.count(`SELECT 1 FROM grants WHERE role = 'clerk'`)
	if id == 1 {
		var subject string
		if err := w.DB().QueryRow(t.Context(), `SELECT subject FROM grants WHERE role = 'clerk'`).Scan(&subject); err != nil {
			t.Fatal(err)
		}
		w.do(204, "DELETE", "/v1/databases/births/grants/"+subject, "")
	}
	w.do(204, "DELETE", "/v1/roles/clerk", "")
	w.do(404, "DELETE", "/v1/roles/clerk", "")
}

func TestStaffHaveTheirOwnRights(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", `,"District":"North","Weight":3`)
	w.birth("Bold", "AA00000002", `,"District":"South","Weight":4`)
	_, in := w.provision("dulam", "", "Registrars")
	registrars := in[0]
	_, in = w.provision("naran", "", "Registrars", "Auditors")
	auditors := in[1]
	solo, _ := w.provision("solo", "")
	c, key := w.Key(permData)
	as := func(user string) headers { return headers{headerReader: user} }
	w.grant("group:"+registrars, `{"services":["data-list","data-delete"],"fields":["Name","District"]}`)
	w.grant("group:"+auditors, `{"services":["data-list"],"fields":["District","Weight"]}`)
	w.grant("person:"+solo, `{"services":["*"]}`)

	// Whoever has a key cannot make itself anybody by a name.
	w.as(key, as("dulam"), 404, "GET", births, "")
	w.do(400, "PUT", "/v1/databases/births/grants/staff:"+c.ID, `{"services":["manage"]}`)
	w.do(404, "PUT", "/v1/databases/births/grants/group:"+solo, `{"services":["data-list"]}`)
	w.grant("staff:"+c.ID, `{"services":["data-list","data-read"],"fields":["Name","District"],"filter":{"field":"District","logic":"==","value":"North"}}`)

	// Only what both may: the system for its staff, and they themselves.
	w.as(key, nil, 403, "GET", births, "")
	w.as(key, as("nobody"), 403, "GET", births, "")
	o := w.read(w.as(key, as("Dulam"), 200, "GET", births, ""))
	if o.get("count") != 1.0 || o.str("results", 0, "Name") != "Bat" || o.get("results", 0, "Weight") != nil {
		t.Errorf("a registrar sees %v", o)
	}
	w.as(key, as("dulam"), 403, "DELETE", births+"/MCTS31/delete", "")
	if o := w.read(w.as(key, as("solo"), 200, "GET", births, "")); o.get("count") != 1.0 || o.get("results", 0, "Mother") != nil {
		t.Errorf("a person with every right sees %v", o)
	}
	// In two groups that both may, one says which.
	if o := w.read(w.as(key, as("naran"), 409, "GET", births, "")); o.str("code") != "WHICH_GROUP" {
		t.Errorf("answered %v", o)
	}
	o = w.read(w.as(key, headers{headerReader: "naran", headerGroup: "auditors"}, 200, "GET", births, ""))
	if o.str("results", 0, "District") != "North" || o.get("results", 0, "Name") != nil || o.get("results", 0, "Weight") != nil {
		t.Errorf("an auditor sees %v", o)
	}
	w.as(key, headers{headerReader: "dulam", headerGroup: "Auditors"}, 403, "GET", births, "")
	// The log says by which right.
	if n := w.count(`SELECT count(*) FROM log WHERE detail->>'grant' = $1 AND record_id IS NOT NULL`, "group:"+auditors); n != 0 {
		t.Error("nothing personal was shown to the auditor, and a record is noted")
	}
	if n := w.count(`SELECT count(*) FROM log WHERE detail->>'grant' = $1 AND record_id IS NOT NULL`, "group:"+registrars); n != 1 {
		t.Errorf("the log has %d readings by the group's right", n)
	}

	// Somebody who is no longer active has nothing.
	_, scim := w.Key(permPeople)
	w.as(scim, nil, 200, "PATCH", "/scim/v2/Users/"+solo, `{"Operations":[{"op":"replace","path":"active","value":false}]}`)
	w.as(key, as("solo"), 403, "GET", births, "")
	w.as(key, nil, 403, "GET", "/scim/v2/Users", "")

	// An officer who signs in with Identity is known by their number.
	w.provision("officer", "CC00000001", "Notaries")
	w.people["officer"] = "CC00000001 registries"
	w.as(key, headers{headerPerson: "officer"}, 404, "GET", births, "")
	_, in = w.provision("other", "", "Notaries")
	w.grant("group:"+in[0], `{"services":["data-read"],"fields":["Name"]}`)
	_, portal := w.Key(permData)
	if o := w.read(w.as(portal, headers{headerPerson: "officer"}, 200, "POST", births+"/read", readBold)); o.str("content", "Name") != "Bold" || o.get("content", "Weight") != nil {
		t.Errorf("the notary reads %v", o)
	}
}

// platform signs people in as the platform does.
func platform(t *testing.T) func(user, email string, roles ...string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(rw).Encode(map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k", "alg": "RS256", "use": "sig", "n": enc(key.N.Bytes()), "e": enc(big.NewInt(int64(key.E)).Bytes())}}})
	}))
	t.Cleanup(s.Close)
	t.Setenv("NEXUS_JWKS_URL", s.URL)
	return func(user, email string, roles ...string) string {
		claims := encode(map[string]any{"iss": "https://nexus.example.mn", "aud": "app_test", "sub": user, "name": user, "email": email, "roles": roles,
			"workspace_id": "00000000-0000-0000-0000-000000000001", "exp": time.Now().Add(time.Hour).Unix()})
		input := enc([]byte(`{"alg":"RS256","kid":"k"}`)) + "." + enc(claims)
		digest := sha256.Sum256([]byte(input))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return input + "." + enc(sig)
	}
}

func TestMembersOfTheWorkspace(t *testing.T) {
	token := platform(t)
	w := newWorld(t)
	w.birth("Bat", "AA00000001", "")
	admin, clerk, stranger := token("u1", "admin@example.mn", "admin"), token("u2", "Clerk@example.mn", "member"), token("u3", "stranger@example.mn", "member")
	w.as(admin, nil, 200, "GET", births, "")
	w.as(admin, nil, 200, "GET", "/v1/databases", "")
	w.as(clerk, nil, 403, "GET", births, "")
	id, _ := w.provision("clerk@example.mn", "")
	w.as(clerk, nil, 404, "GET", births, "")
	w.grant("person:"+id, `{"services":["data-list"],"fields":["Name"]}`)
	if o := w.read(w.as(clerk, nil, 200, "GET", births, "")); o.str("results", 0, "Name") != "Bat" || o.get("results", 0, "Mother") != nil {
		t.Errorf("the clerk sees %v", o)
	}
	w.as(clerk, nil, 403, "GET", "/v1/databases", "")
	w.as(clerk, nil, 403, "GET", "/v1/databases/births/log", "")
	w.as(stranger, nil, 403, "GET", births, "")
	// Nobody is another by a header.
	w.as(stranger, headers{headerReader: "clerk@example.mn"}, 403, "GET", births, "")
}

func TestSomebodyActsForAnother(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", "")
	w.birth("Bold", "AA00000002", "")
	w.people["hers"], w.people["his"] = "BB00000005 registries", "AA00000002 registries"
	_, portal := w.Key(permData)
	w.grant(subjectPeople, `{"services":["data-list","data-create","data-update"],"own":true}`)
	forBat := headers{headerPerson: "hers", headerPersonAbout: "aa00000001"}
	if o := w.read(w.as(portal, forBat, 403, "GET", births, "")); o.str("code") != "NO_MANDATE" {
		t.Errorf("answered %v", o)
	}
	const about = `"holder":"BB00000005","person":"AA00000001"`
	for _, bad := range []string{`{"holder":"X","person":"x","kind":"parent","basis":"b"}`, `{` + about + `,"kind":"friend","basis":"b"}`, `{` + about + `,"kind":"parent"}`,
		`{` + about + `,"kind":"parent","basis":"b","until":"2020-01-01T00:00:00Z"}`, `{` + about + `,"kind":"parent","basis":"b","services":["data-nothing"]}`} {
		w.do(400, "POST", "/v1/databases/births/mandates", bad)
	}
	id := w.do(201, "POST", "/v1/databases/births/mandates", `{`+about+`,"kind":"guardian","basis":"Court 12/2026","services":["data-list","data-update"]}`).str("id")
	if o := w.read(w.as(portal, forBat, 200, "GET", births, "")); o.get("count") != 1.0 || o.str("results", 0, "Name") != "Bat" {
		t.Errorf("the guardian sees %v", o)
	}
	w.as(portal, forBat, 403, "POST", births+"/create", `{"write":{"content":{"Name":"X","Mother":"AA00000001"}}}`) // not a service of the mandate
	w.as(portal, forBat, 404, "PUT", births+"/update", `{"query":{"content":{"Name":"Bold"}},"write":{"content":{"Weight":3}}}`)
	w.as(portal, headers{headerPerson: "his", headerPersonAbout: "AA00000001"}, 403, "GET", births, "")
	if o := w.read(w.as(portal, headers{headerPerson: "hers"}, 200, "GET", births, "")); o.get("count") != 0.0 {
		t.Errorf("her own are %v", o)
	}
	// The one it is about sees who, and why.
	w.people["bat"] = "AA00000001 registries"
	var usage []object
	if err := json.Unmarshal(w.as(portal, headers{headerPerson: "bat"}, 200, "GET", "/v1/me/usage", "").Body.Bytes(), &usage); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, u := range usage {
		seen = seen || u.str("action") == "read" && u.str("readerId") == "BB00000005" && u.str(references, 0, "ReferenceID") == "guardian: Court 12/2026"
	}
	if !seen {
		t.Errorf("the usage is %v", usage)
	}
	if o := w.do(200, "GET", "/v1/databases/births/mandates", ""); o.str("mandates", 0, "holder") != "BB00000005" || o.str("mandates", 0, "person") != "AA00000001" {
		t.Errorf("the mandates are %v", o)
	}
	if n := w.count(`SELECT (SELECT count(*) FROM mandates m WHERE m::text ~ '0000000[15]') + (SELECT count(*) FROM log WHERE log::text ~ '[AB][AB]0000000[15]')`); n != 0 {
		t.Error("the people are readable in the database")
	}
	if _, err := w.DB().Exec(t.Context(), `UPDATE mandates SET until = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	w.as(portal, forBat, 403, "GET", births, "")
	w.do(204, "DELETE", "/v1/databases/births/mandates/"+id, "")
	w.do(404, "DELETE", "/v1/databases/births/mandates/"+id, "")
}

func TestAConsentIsCheckedEachTime(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", "")
	w.birth("Bold", "AA00000002", "")
	w.do(400, "PUT", "/v1/databases/births/grants/people", `{"services":["data-list"],"consent":"7"}`)
	key := w.client(`{"services":["data-list","data-read","data-schema"],"consent":"7"}`)
	const his, hers, other = "10000000-0000-0000-0000-000000000001", "10000000-0000-0000-0000-000000000002", "10000000-0000-0000-0000-000000000003"
	w.agree(his, "7 AA00000001")
	w.agree(hers, "7 AA00000002")
	w.agree(other, "8 AA00000001")
	by := func(consent, person string) headers {
		return headers{headerConsent: consent, headerPersonAbout: person}
	}
	w.as(key, nil, 200, "GET", births+"/schema", "") // shows no record
	for name, h := range map[string]headers{"none": nil, "no person": {headerConsent: his}, "no consent": {headerPersonAbout: "AA00000001"}, "another's": by(hers, "AA00000001"),
		"to something else": by(other, "AA00000001"), "unknown": by("10000000-0000-0000-0000-000000000009", "AA00000001"), "no number": by("../../config/", "AA00000001")} {
		if o := w.read(w.as(key, h, 403, "GET", births, "")); o.str("code") != "NO_CONSENT" {
			t.Errorf("%s: %v", name, o)
		}
	}
	if o := w.read(w.as(key, by(his, "AA00000001"), 200, "GET", births, "")); o.get("count") != 1.0 || o.str("results", 0, "Name") != "Bat" {
		t.Errorf("with a consent: %v", o)
	}
	w.as(key, by(his, "AA00000001"), 404, "POST", births+"/read", readBold)
	w.agree(his, "7 AA00000001 off") // taken back
	w.as(key, by(his, "AA00000001"), 403, "GET", births, "")
	if w.count(`SELECT count(*) FROM grants WHERE consent <> '' AND services <> '{}'`) != 0 {
		t.Error("the release before would let in without a consent")
	}
	// Without an answer nothing is shown.
	w.g.consents.url = "http://127.0.0.1:1"
	w.as(key, by(hers, "AA00000002"), 503, "GET", births, "")
}

func TestSharedLinksForSome(t *testing.T) {
	w := newWorld(t)
	id := w.birth("Bat", "AA00000001", `,"District":"North"`)
	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","sharing":true}`)
	_, in := w.provision("dulam", "", "Registrars")
	w.provision("solo", "")
	c, key := w.Key(permData)
	share := func(status int, more string) object {
		t.Helper()
		return w.do(status, "POST", "/v1/databases/births/shares", `{"record":"`+id+`","fields":["Name"],"hours":1`+more+`}`)
	}
	token := func(o object) string { return strings.TrimPrefix(o.str("url"), "https://registries.example.mn/share/") }

	open := share(201, "")
	if !strings.HasPrefix(open.str("qr"), "<svg ") || strings.Contains(open.str("qr"), token(open)) {
		t.Errorf("the picture is %.80s", open.str("qr"))
	}
	page := w.as("", nil, 200, "GET", "/share/"+token(open), "").Body.String()
	if strings.Count(page, open.str("id")[:8]) != 60 {
		t.Error("the page does not say which link it is from")
	}

	share(400, `,"openers":[]`)
	share(400, `,"openers":["staff:`+c.ID+`"]`)
	share(404, `,"openers":["group:`+c.ID+`"]`)
	some := share(201, `,"openers":["group:`+in[0]+`"]`)
	w.as("", nil, 404, "GET", "/share/"+token(some), "")
	at := "/v1/shares/" + token(some)
	w.as("", nil, 401, "GET", at, "")
	w.as(key, headers{headerReader: "dulam"}, 404, "GET", at, "") // the system is not trusted with who is there
	w.grant("staff:"+c.ID, `{"services":["data-list"]}`)
	w.as(key, headers{headerReader: "solo"}, 404, "GET", at, "")
	if o := w.read(w.as(key, headers{headerReader: "dulam"}, 200, "GET", at, "")); o.str("fields", 0, "value") != "Bat" || o.len("fields") != 1 {
		t.Errorf("the group's link shows %v", o)
	}
	if w.count(`SELECT count(*) FROM shares WHERE hash = $1`, shareHash(token(some), false)) != 0 {
		t.Error("the release before would open it to everybody")
	}

	// One that needs a consent works as long as there is one.
	const consent = "10000000-0000-0000-0000-000000000001"
	share(400, `,"consent":"`+consent+`"`)
	share(403, `,"agreement":"7","consent":"`+consent+`"`)
	w.agree(consent, "7 AA00000009")
	share(403, `,"agreement":"7","consent":"`+consent+`"`)
	w.agree(consent, "7 AA00000001")
	agreed := token(share(201, `,"agreement":"7","consent":"`+consent+`"`))
	w.as("", nil, 200, "GET", "/share/"+agreed, "")
	w.agree(consent, "7 AA00000001 off")
	w.as("", nil, 404, "GET", "/share/"+agreed, "")
	w.g.consents.url = "http://127.0.0.1:1"
	w.as("", nil, 503, "GET", "/share/"+agreed, "")
	if o := w.do(200, "GET", "/v1/databases/births/shares", ""); o.len("shares") != 3 || o.get("shares", 0, "url") != nil {
		t.Errorf("the links are %v", o)
	}
}

func TestThePictureIsTheCode(t *testing.T) {
	const address = "https://registries.example.mn/share/x"
	code, err := qr.Encode(address, qr.M)
	if err != nil {
		t.Fatal(err)
	}
	svg, err := picture(address)
	if err != nil {
		t.Fatal(err)
	}
	black := map[[2]int]bool{}
	for _, m := range regexp.MustCompile(`M(\d+) (\d+)h(\d+)v1h-\d+z`).FindAllStringSubmatch(svg, -1) {
		x, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		wide, _ := strconv.Atoi(m[3])
		for i := range wide {
			black[[2]int{x - 4 + i, y - 4}] = true
		}
	}
	for y := range code.Size {
		for x := range code.Size {
			if black[[2]int{x, y}] != code.Black(x, y) {
				t.Fatalf("%d, %d is not what the code has", x, y)
			}
		}
	}
}

// What holds for the grant of a key holds for each other way to have a right.

func TestNoOtherRightIsTheDatabaseItself(t *testing.T) {
	w := newWorld(t)
	person, in := w.provision("dulam", "", "Registrars")
	c, key := w.Key(permData, permManage)
	w.grant("staff:"+c.ID, `{"services":["*"]}`)
	w.grant("person:"+person, `{"services":["*"]}`)
	w.grant("group:"+in[0], `{"services":["*"]}`)
	there := headers{headerReader: "dulam"}
	w.as(key, there, 200, "GET", births, "")
	w.as(key, there, 404, "GET", "/v1/databases/births", "")
	w.as(key, there, 404, "PUT", "/v1/databases/births/grants/client:"+c.ID, `{"services":["manage"]}`)
	w.as(key, there, 404, "POST", "/v1/databases/births/mandates", `{"holder":"BB00000005","person":"AA00000001","kind":"parent","basis":"b"}`)
	agreed := w.client(`{"services":["*"],"consent":"7"}`)
	w.as(agreed, nil, 404, "GET", "/v1/databases/births/shares", "")
}

func TestEventsKeepToRolesAndConsents(t *testing.T) {
	w := newWorld(t)
	w.do(200, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["data-list"]}`)
	system := func(grant string) string {
		c, key := w.Key(permData, blocksdk.PermWebhooks)
		w.do(200, "PUT", "/v1/databases/births/grants/client:"+c.ID, grant)
		w.as(key, nil, 201, "POST", "/webhooks", `{"url":"https://example.mn/hook","events":["record.changed"]}`)
		return c.ID
	}
	clerk, agreed := system(`{"role":"clerk"}`), system(`{"services":["data-list"],"consent":"7"}`)
	told := func(id string) int {
		return w.count(`SELECT count(*) FROM block_deliveries d JOIN block_subscriptions s ON s.id = d.subscription_id WHERE s.client_id::text = $1`, id)
	}
	w.birth("Bat", "AA00000001", `,"District":"South"`)
	if told(clerk) != 1 || told(agreed) != 0 {
		t.Errorf("the clerk was told %d times, and who needs a consent %d times", told(clerk), told(agreed))
	}
	w.do(200, "PUT", "/v1/databases/births/services/data-list", `{"filter":{"field":"District","logic":"==","value":"North"}}`)
	w.birth("Bold", "AA00000002", `,"District":"South"`)
	if told(clerk) != 1 {
		t.Error("the clerk was told of a record that the service does not show")
	}
}

func TestAGroupThatARoleOrASystemMasksIsNotSearched(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"homes","name":"Homes","schema":{"type":"object","properties":{"No":{"type":"string","primaryKey":true},
		"Home":{"type":"object","personalData":true,"properties":{"Phone":{"type":"string"},"Flat":{"type":"object","properties":{"Door":{"type":"string"}}}}}}}}`)
	w.do(200, "POST", "/v1/databases/homes/publish", `{}`)
	w.do(200, "POST", "/data/homes/1.0/create", `{"write":{"content":{"No":"1","Home":{"Phone":"99112233","Flat":{"Door":"17a"}}}}}`)
	w.do(200, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["data-list","data-exists"],"personal":"mask"}`)
	role, clerk := w.Key(permData)
	w.do(200, "PUT", "/v1/databases/homes/grants/client:"+role.ID, `{"role":"clerk"}`)
	person, _ := w.provision("dulam", "")
	system, staff := w.Key(permData)
	w.do(200, "PUT", "/v1/databases/homes/grants/person:"+person, `{"services":["*"]}`)
	w.do(200, "PUT", "/v1/databases/homes/grants/staff:"+system.ID, `{"services":["*"],"masked":["Home"]}`)
	for key, who := range map[string]headers{clerk: nil, staff: {headerReader: "dulam"}} {
		if o := w.read(w.as(key, who, 200, "GET", "/data/homes/1.0", "")); o.str("results", 0, "Home") != "••••" || o.str("results", 0, "No") != "1" {
			t.Errorf("shown is %v", o)
		}
		for _, query := range []string{"filter=Home/Phone&search=9.*", "query.Home/Phone=99112233", "orderBy=Home/Phone", "filter=Home/Flat/Door&search=1.*"} {
			w.as(key, who, 400, "GET", "/data/homes/1.0?"+query, "")
		}
		if o := w.read(w.as(key, who, 200, "GET", "/data/homes/1.0?search=99112233", "")); o.get("count") != 0.0 {
			t.Error("the number is found")
		}
		w.as(key, who, 400, "POST", "/data/homes/1.0/exists", `{"query":{"content":{"Home":{"Phone":"99112233"}}}}`)
	}
}

func TestALinkKeepsToRolesAndConsents(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"cars","name":"Cars","schema":{"type":"object","properties":{"Plate":{"type":"string","primaryKey":true},"Vin":{"type":"string","unique":true,"personalData":true}}}}`)
	w.do(200, "POST", "/v1/databases/cars/publish", `{}`)
	w.do(200, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["data-exists"],"personal":"mask"}`)
	person, _ := w.provision("dulam", "")
	c, key := w.Key(permData, permManage)
	n := 0
	link := func(status int, field, subject, grant string, more headers) {
		t.Helper()
		w.do(200, "PUT", "/v1/databases/cars/grants/"+subject, grant)
		n++
		w.as(key, nil, 201, "POST", "/v1/databases", fmt.Sprintf(`{"code":"mine%d","name":"Mine","schema":{"type":"object","properties":{"Car":{"type":"string","link":{"database":"cars","field":%q}}}}}`, n, field))
		w.as(key, more, status, "POST", fmt.Sprintf("/v1/databases/mine%d/publish", n), `{}`)
		w.do(204, "DELETE", "/v1/databases/cars/grants/"+subject, "")
	}
	mine := "client:" + c.ID
	link(200, "Plate", mine, `{"role":"clerk"}`, nil)
	link(409, "Vin", mine, `{"role":"clerk"}`, nil)
	link(409, "Plate", mine, `{"services":["data-exists"],"consent":"7"}`, nil)
	// It would stay when that person is not there any more.
	w.do(200, "PUT", "/v1/databases/cars/grants/person:"+person, `{"services":["*"]}`)
	link(409, "Plate", "staff:"+c.ID, `{"services":["*"]}`, headers{headerReader: "dulam"})
}

func TestAFileIsTheirsWhoSentItAsStaff(t *testing.T) {
	w := newWorld(t)
	_, in := w.provision("dulam", "", "Registrars")
	w.provision("naran", "", "Registrars")
	c, key := w.Key(permData)
	w.grant("group:"+in[0], `{"services":["data-create","data-upload"]}`)
	w.grant("staff:"+c.ID, `{"services":["*"]}`)
	file := fmt.Sprint(w.read(w.as(key, headers{headerReader: "dulam"}, 201, "POST", births+"/files", `{"name":"a.pdf","type":"application/pdf","content":"`+base64.StdEncoding.EncodeToString([]byte("%PDF-1.7 paper"))+`"}`)).get(keyFile))
	content := `{"write":{"content":{"Name":"Tuya","Mother":"AA00000001","Paper":{"$documentId":` + file + `}}}}`
	w.as(key, headers{headerReader: "naran"}, 400, "POST", births+"/create", content)
	w.as(key, headers{headerReader: "Dulam"}, 200, "POST", births+"/create", content)
}

func TestWhatBecamePersonalIsSoByARoleAndALink(t *testing.T) {
	w := newWorld(t)
	schema := func(phone, pin string) string {
		return `{"type":"object","properties":{"No":{"type":"string","primaryKey":true},"Phone":{"type":"string"` + phone + `},"Pin":{"type":"string"` + pin + `}}}`
	}
	w.do(201, "POST", "/v1/databases", `{"code":"shops","name":"Shops","schema":`+schema("", "")+`}`)
	w.do(200, "PUT", "/v1/databases/shops", `{"name":"Shops","sharing":true}`)
	w.do(200, "PUT", "/v1/databases/shops/key", `{}`)
	w.do(200, "POST", "/v1/databases/shops/publish", `{}`)
	id := w.do(200, "POST", "/data/shops/1.0/create", `{"write":{"content":{"No":"1","Phone":"99112233","Pin":"1234"}}}`).str("content", keyRecord)
	link := strings.TrimPrefix(w.do(201, "POST", "/v1/databases/shops/shares", `{"record":"`+id+`","fields":["No","Pin"],"hours":2}`).str("url"), "https://registries.example.mn")
	w.do(200, "PUT", "/v1/roles/clerk", `{"name":"Clerk","services":["data-list"],"personal":"hide"}`)
	c, key := w.Key(permData)
	w.do(200, "PUT", "/v1/databases/shops/grants/client:"+c.ID, `{"role":"clerk"}`)
	if o := w.read(w.as(key, nil, 200, "GET", "/data/shops/1.0", "")); o.str("results", 0, "Phone") != "99112233" {
		t.Errorf("before: %v", o)
	}
	w.do(200, "PUT", "/v1/databases/shops/schema", schema(`,"personalData":true`, `,"secret":true`))
	w.do(200, "POST", "/v1/databases/shops/publish", `{"acceptBreaking":true}`)
	if o := w.read(w.as(key, nil, 200, "GET", "/data/shops/1.0", "")); o.get("results", 0, "Phone") != nil || o.str("results", 0, "No") != "1" {
		t.Errorf("after, by the older version: %v", o)
	}
	if page := w.as("", nil, 200, "GET", link, "").Body.String(); strings.Contains(page, "1234") {
		t.Error("the link shows what became a secret")
	}
}

func TestLinksForSomeHaveALimitEach(t *testing.T) {
	t.Setenv(blocksdk.EnvRate, "60") // ten at once
	w := newWorld(t)
	id := w.birth("Bat", "AA00000001", "")
	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","sharing":true}`)
	const consent = "10000000-0000-0000-0000-000000000001"
	w.agree(consent, "7 AA00000001")
	link := func() string {
		return strings.TrimPrefix(w.do(201, "POST", "/v1/databases/births/shares", `{"record":"`+id+`","fields":["Name"],"hours":2,"agreement":"7","consent":"`+consent+`"}`).str("url"), "https://registries.example.mn")
	}
	one, other := link(), link()
	spent := false
	for range 30 {
		req := httptest.NewRequest("GET", one, nil)
		rec := httptest.NewRecorder()
		w.Router.ServeHTTP(rec, req)
		spent = spent || rec.Code == http.StatusTooManyRequests
	}
	if !spent {
		t.Error("the link has no limit")
	}
	w.as("", nil, 404, "GET", "/share/guess", "")
	w.as("", nil, 200, "GET", other, "")
}
