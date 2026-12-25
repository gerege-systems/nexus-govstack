package main

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blocktest"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
	"github.com/xuri/excelize/v2"
)

func TestTheManifestIsValid(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m catalog.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateManifest(m, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if m.ID != options().ID {
		t.Errorf("the manifest is of %s and the block is %s", m.ID, options().ID)
	}
}

// world is a block with a registry of births that is published.
type world struct {
	blocktest.Block
	t   *testing.T
	g   *registries
	key string // manages births

	mu     sync.Mutex
	people map[string]string // tokens of the Identity block that stands in
	agreed map[string]string // consents of the Consent block that does: their agreement, whose they are, and "off" when taken back
}

const birthsJSON = `{"code":"births","name":"Births","classification":"open","schema":{"type":"object","incrementIndex":30,"required":["Name","Mother"],"properties":{
	"ID":{"type":"string","primaryKey":true,"readOnly":true,"description":"Registration number","example":"MCTS31",
		"triggers":[{"conditions":[{"logic":"==","value":""}],"actions":[{"type":"set-value","value":"MCTS{indexNoByCode}"}]}]},
	"Name":{"type":"string","maxLength":40,"personalData":true},
	"Mother":{"type":"string","personalDataId":true,"pattern":"[A-Z]{2}[0-9]{8}"},
	"Born":{"type":"string","format":"date"},
	"Weight":{"type":"number","minimum":0.2,"maximum":9},
	"District":{"type":"string","enum":["North","South"]},
	"Diagnosis":{"type":"string","secret":true},
	"Paper":{"type":"string","format":"file","accept":["application/pdf"]},
	"Place":{"type":"object","format":"geo-point"},
	"Visits":{"type":"array","items":{"type":"object","properties":{"Day":{"type":"string","format":"date"},"Note":{"type":"string","secret":true}}}}}}}`

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, people: map[string]string{}, agreed: map[string]string{}}
	identity := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		who, scope, _ := strings.Cut(w.people[r.FormValue("token")], " ")
		_ = json.NewEncoder(rw).Encode(map[string]any{"active": who != "", "individual_id": who, "scope": "openid " + scope})
	}))
	t.Cleanup(identity.Close)
	consent := httptest.NewServer(http.HandlerFunc(w.consentBlock))
	t.Cleanup(consent.Close)
	w.Block = blocktest.New(t, options(), func(b *blocksdk.Block) {
		w.g = setup(b, settings{identity: neighbour{identity.URL, "blk_x", identity.Client()}, address: "https://registries.example.mn",
			consents: consents{neighbour{consent.URL, "blk_y", consent.Client()}, "civil", ""}, scripts: true})
	})
	_, w.key = w.Key(permManage, permData, permAudit, blocksdk.PermWebhooks)
	w.do(201, "POST", "/v1/databases", birthsJSON)
	w.do(200, "PUT", "/v1/databases/births/key", `{}`)
	w.do(200, "POST", "/v1/databases/births/publish", `{}`)
	return w
}

// object is an answer, read by path.
type object map[string]any

func (o object) get(path ...any) any {
	var at any = map[string]any(o)
	for _, step := range path {
		switch key := step.(type) {
		case string:
			m, _ := at.(map[string]any)
			at = m[key]
		case int:
			l, _ := at.([]any)
			if key >= len(l) {
				return nil
			}
			at = l[key]
		}
	}
	return at
}

func (o object) str(path ...any) string { s, _ := o.get(path...).(string); return s }

func (o object) len(path ...any) int { l, _ := o.get(path...).([]any); return len(l) }

const references = "refrences" //nolint:misspell // so GovStack spells it

type headers map[string]string

// as sends a request with a key and more headers.
func (w *world) as(key string, more headers, status int, method, path, body string) *httptest.ResponseRecorder {
	w.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range more {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.Router.ServeHTTP(rec, req)
	if rec.Code != status {
		w.t.Fatalf("%s %s answered %d %s, want %d", method, path, rec.Code, rec.Body, status)
	}
	return rec
}

func (w *world) read(rec *httptest.ResponseRecorder) object {
	w.t.Helper()
	var o object
	if rec.Body.Len() > 0 && rec.Body.Bytes()[0] == '{' {
		if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
			w.t.Fatal(err)
		}
	}
	return o
}

func (w *world) do(status int, method, path, body string) object {
	w.t.Helper()
	return w.read(w.as(w.key, nil, status, method, path, body))
}

const births = "/data/births/1.0"

// birth writes a record and answers its number.
func (w *world) birth(name, mother, more string) string {
	w.t.Helper()
	return w.do(200, "POST", births+"/create", fmt.Sprintf(`{"write":{"content":{"Name":%q,"Mother":%q%s}}}`, name, mother, more)).str("content", keyRecord)
}

func (w *world) count(sql string, args ...any) (n int) {
	w.t.Helper()
	if err := w.DB().QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// client is another system, with these services of births.
func (w *world) client(grant string) string {
	w.t.Helper()
	c, key := w.Key(permData, permManage)
	if grant != "" {
		w.do(200, "PUT", "/v1/databases/births/grants/client:"+c.ID, grant)
	}
	return key
}

func TestTheOpenAPIDocumentIsTheRoutes(t *testing.T) {
	if err := newWorld(t).CheckOpenAPI(); err != nil {
		t.Error(err)
	}
}

func TestARecordIsWrittenAndFound(t *testing.T) {
	w := newWorld(t)
	made := w.do(200, "POST", births+"/create", `{"write":{"content":{"Name":"Bat","Mother":"AA00000001","Weight":3.40,"Born":"2026-01-02","District":"North","Place":{"lat":47.9,"lon":106.9}}}}`)
	if made.str("content", "ID") != "MCTS31" {
		t.Errorf("the first number is %v", made.get("content", "ID"))
	}
	id := made.str("content", keyRecord)
	w.birth("Bold", "AA00000002", `,"Weight":2.9,"District":"South"`)

	if o := w.do(200, "POST", births+"/read", `{"query":{"content":{"Weight":3.4}}}`); o.str("content", "Name") != "Bat" {
		t.Errorf("found %v", o)
	}
	if o := w.do(404, "POST", births+"/read", `{"query":{"content":{"Name":"Nobody"}}}`); o.str("detail") != "no record found" {
		t.Errorf("GovStack's words are missing: %v", o)
	}
	for body, want := range map[string]bool{`{"query":{"content":{"Name":"Bat"}}}`: true, `{"query":{"content":{"Name":"Bat","Weight":1}}}`: false} {
		if o := w.do(200, "POST", births+"/exists", body); o.get("answer", "status") != want {
			t.Errorf("%s exists: %v", body, o)
		}
	}
	if o := w.do(200, "POST", births+"/exists", `{"Name":"Bat"}`); o.get("answer", "status") != true {
		t.Errorf("as GovStack's tests ask it: %v", o)
	}
	if got := w.as(w.key, nil, 200, "GET", births+"/"+id+"/read-value/Name.json", "").Body.String(); strings.TrimSpace(got) != `"Bat"` {
		t.Errorf("the value is %s", got)
	}
	if got := w.as(w.key, nil, 200, "GET", births+"/MCTS31/readValue/Weight.json", "").Body.String(); strings.TrimSpace(got) != `3.40` {
		t.Errorf("the value is %s", got)
	}

	o := w.do(200, "PUT", births+"/update", `{"query":{"content":{"ID":"MCTS31"}},"write":{"content":{"Name":"Bataa","Born":null}}}`)
	if o.str("content", "Name") != "Bataa" || o.get("content", "Born") != nil || o.str("content", "District") != "North" {
		t.Errorf("updated to %v", o)
	}
	if o := w.do(200, "PUT", births+"/updateEntries", `{"query":{"content":{"District":"South"}},"write":{"content":{"District":"North"}}}`); o.get("count") != 1.0 {
		t.Errorf("updated %v", o)
	}
	w.do(409, "PUT", births+"/update", `{"query":{"content":{"District":"North"}},"write":{"content":{"District":"South"}}}`)
	w.do(404, "PUT", births+"/update", `{"query":{"content":{"Name":"Nobody"}},"write":{"content":{"District":"South"}}}`)
	if o := w.do(200, "POST", births+"/update-or-create", `{"query":{"content":{"Name":"Dorj"}},"write":{"content":{"Name":"Dorj","Mother":"AA00000003"}}}`); o.str("content", "ID") != "MCTS33" {
		t.Errorf("made %v", o)
	}
	if o := w.do(201, "POST", births+"/createEntries", `{"write":[{"content":{"Name":"A","Mother":"AA00000004"}},{"content":{"Name":"B","Mother":"AA00000004"}}]}`); o.get("count") != 2.0 {
		t.Errorf("made %v", o)
	}
	// One that is wrong, and none is written.
	w.do(400, "POST", births+"/createEntries", `{"write":[{"content":{"Name":"C","Mother":"AA00000004"}},{"content":{"Name":"D"}}]}`)
	if o := w.do(200, "GET", births, ""); o.get("count") != 5.0 || o.len("results") != 5 {
		t.Errorf("there are %v", o.get("count"))
	}
	w.do(204, "DELETE", births+"/MCTS31/delete", "")
	w.do(404, "DELETE", births+"/"+id+"/delete", "")
}

func TestManyAreDeletedOrNone(t *testing.T) {
	w := newWorld(t)
	for i := range 4 {
		w.birth(fmt.Sprint("Child ", i), "AA00000001", `,"District":"North"`)
	}
	south := w.birth("Bold", "AA00000002", `,"District":"South"`)
	w.do(201, "POST", "/v1/databases", `{"code":"cards","name":"Cards","schema":{"type":"object","properties":{"Child":{"type":"string","link":{"database":"births","field":"ID"}}}}}`)
	w.do(200, "POST", "/v1/databases/cards/publish", `{}`)
	card := w.do(200, "POST", "/data/cards/1.0/create", `{"write":{"content":{"Child":"MCTS32"}}}`).str("content", keyRecord)

	const north = `{"query":{"content":{"District":"North"}}}`
	w.do(400, "POST", births+"/deleteEntries", `{"query":{"content":{}}}`)
	w.do(400, "POST", births+"/deleteEntries", `{}`)
	w.do(400, "POST", births+"/deleteEntries", `{"records":[]}`)
	w.do(400, "POST", births+"/deleteEntries", `{"records":["`+south+`"],"query":{"content":{"District":"North"}}}`)
	// One is linked to, so all of them stay.
	if o := w.do(409, "POST", births+"/deleteEntries", north); o.str("code") != "LINKED" || w.count(`SELECT count(*) FROM records`) != 6 {
		t.Errorf("answered %v", o)
	}
	if w.count(`SELECT count(*) FROM log WHERE action = 'delete'`) != 0 {
		t.Error("the log has a deletion that did not happen")
	}
	w.do(404, "POST", births+"/deleteEntries", `{"records":["`+south+`","00000000-0000-0000-0000-000000000009"]}`)
	key := w.client(`{"services":["data-delete-entries"],"filter":{"field":"District","logic":"==","value":"North"}}`)
	w.as(key, nil, 404, "POST", births+"/deleteEntries", `{"records":["`+south+`"]}`)
	w.do(200, "POST", "/data/cards/1.0/delete-entries", `{"records":["`+card+`"]}`)
	if o := w.read(w.as(key, nil, 200, "POST", births+"/deleteEntries", north)); o.get("count") != 4.0 {
		t.Errorf("deleted %v", o)
	}
	if w.count(`SELECT count(*) FROM records`) != 1 || w.count(`SELECT count(*) FROM log WHERE action = 'delete'`) != 5 {
		t.Error("not the four, or not each of them in the log")
	}
	if o := w.do(200, "POST", births+"/deleteEntries", north); o.get("count") != 0.0 {
		t.Errorf("asked again: %v", o)
	}

	// Those that link to each other go together, whichever is older.
	w.do(201, "POST", "/v1/databases", `{"code":"units","name":"Units","schema":{"type":"object","properties":{"Code":{"type":"string","primaryKey":true},"Kind":{"type":"string"},"Under":{"type":"string","link":{"database":"units","field":"Code"}}}}}`)
	w.do(200, "POST", "/v1/databases/units/publish", `{}`)
	w.do(201, "POST", "/data/units/1.0/createEntries", `{"write":[{"content":{"Code":"A","Kind":"x"}},{"content":{"Code":"B","Kind":"x","Under":"A"}},{"content":{"Code":"C","Kind":"x","Under":"B"}}]}`)
	w.do(200, "PUT", "/data/units/1.0/update", `{"query":{"content":{"Code":"A"}},"write":{"content":{"Under":"A"}}}`)
	if o := w.do(200, "POST", "/data/units/1.0/deleteEntries", `{"query":{"content":{"Kind":"x"}}}`); o.get("count") != 3.0 {
		t.Errorf("deleted %v", o)
	}
}

func TestWhatIsWrongIsRefused(t *testing.T) {
	w := newWorld(t)
	for _, content := range []string{
		`{"Name":"Bat"}`,                        // required
		`{"Name":"Bat","Mother":"AA0000000"}`,   // the pattern
		`{"Name":"Bat","Mother":"xAA00000001"}`, // the whole of it
		`{"Name":7,"Mother":"AA00000001"}`,
		`{"Name":"Bat","Mother":"AA00000001","Weight":90}`,
		`{"Name":"Bat","Mother":"AA00000001","Born":"2026-02-30"}`,
		`{"Name":"Bat","Mother":"AA00000001","District":"West"}`,
		`{"Name":"Bat","Mother":"AA00000001","Other":1}`,
		`{"Name":"Bat","Mother":"AA00000001","ID":"MINE"}`,
		`{"Name":"Bat","Mother":"AA00000001","Place":{"lat":100,"lon":0}}`,
		`{"Name":"Bat","Mother":"AA00000001","Paper":{"$documentId":1}}`,
	} {
		w.do(400, "POST", births+"/create", `{"write":{"content":`+content+`}}`)
	}
	if o := w.do(200, "POST", births+"/validate", `{"write":{"content":{"Name":"Bat"}}}`); o.get("valid") != false || o.str("problems", 0, "field") != "Mother" {
		t.Errorf("validate says %v", o)
	}
	if o := w.do(200, "POST", births+"/validate", `{"write":{"content":{"Name":"Bat","Mother":"AA00000001"}}}`); o.get("valid") != true {
		t.Errorf("validate says %v", o)
	}
	if n := w.count(`SELECT count(*) FROM records`); n != 0 {
		t.Errorf("%d records were written", n)
	}
	for _, query := range []string{`{}`, `{"Diagnosis":"x"}`, `{"Name":""}`, `{"$recordId":"x"}`} {
		w.do(400, "POST", births+"/read", `{"query":{"content":`+query+`}}`)
	}
	w.do(404, "GET", "/data/births/9.9", "")
	w.do(404, "GET", "/data/other/1.0", "")
}

func TestAListIsSearched(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat-Erdene", "AA00000001", `,"Weight":3.1,"Born":"2026-03-01"`)
	w.birth("Bold", "AA00000002", `,"Weight":10e-1,"Born":"2026-01-01","Diagnosis":"zebra"`)
	w.birth("Дорж", "AA00000003", `,"Weight":2.5,"Born":"2026-02-01"`)
	for query, want := range map[string][]string{
		"search=bat": {"Bat-Erdene"},
		"search=дор": {"Дорж"},
		"search=b.*&filter=Name&ordering=descending": {"Bold", "Bat-Erdene"},
		"orderBy=Weight":                   {"Bold", "Дорж", "Bat-Erdene"},
		"orderBy=Born&ordering=descending": {"Bat-Erdene", "Дорж", "Bold"},
		"query.Weight=1.0":                 {"Bold"},
		"search=zebra":                     {},
		"search=AA0000000[13]":             {"Bat-Erdene", "Дорж"},
		"page=2&pageSize=2":                {"Дорж"},
	} {
		o := w.do(200, "GET", births+"?"+query, "")
		got := []string{}
		for i := range o.len("results") {
			got = append(got, o.str("results", i, "Name"))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s finds %v, want %v", query, got, want)
		}
	}
	o := w.do(200, "GET", births+"?pageSize=2", "")
	if o.str("next") != births+"?page=2&pageSize=2" {
		t.Errorf("the next page is %q", o.str("next"))
	}
	for _, query := range []string{"search=(", "search=(&filter=Name", "filter=Diagnosis&search=z", "orderBy=Other", "ordering=up", "page=0", "pageSize=5000", "query.Visits=1", "query.Weight=x"} {
		w.do(400, "GET", births+"?"+query, "")
	}
	// PostgreSQL has other regular expressions than Go: what only one of them
	// takes is refused and is no error of the block.
	w.do(400, "GET", births+`?filter=Name&search=\pL`, "")
}

func TestACallerSeesOnlyWhatWasGranted(t *testing.T) {
	w := newWorld(t)
	north := w.birth("Bat", "AA00000001", `,"District":"North","Weight":3,"Diagnosis":"flu"`)
	south := w.birth("Bold", "AA00000002", `,"District":"South"`)

	w.as(w.client(""), nil, 404, "GET", births, "")
	key := w.client(`{"services":["data-list","data-read","data-exists","data-create","data-update","data-read-value","data-delete"],"fields":["ID","Name","Mother","District"],"masked":["Mother"],
		"filter":{"field":"District","logic":"==","value":"North"}}`)
	o := w.read(w.as(key, nil, 200, "GET", births, ""))
	if o.get("count") != 1.0 || o.str("results", 0, "Mother") != "••••01" || o.get("results", 0, "Weight") != nil {
		t.Errorf("the client sees %v", o)
	}
	// Nothing tells what is outside of the grant.
	w.as(key, nil, 400, "POST", births+"/exists", `{"query":{"content":{"Mother":"AA00000001"}}}`)
	w.as(key, nil, 400, "POST", births+"/exists", `{"query":{"content":{"Weight":3}}}`)
	w.as(key, nil, 400, "GET", births+"?filter=Mother&search=AA", "")
	if o := w.read(w.as(key, nil, 200, "GET", births+"?search=AA00000001", "")); o.get("count") != 0.0 {
		t.Error("a masked field is searched")
	}
	if o := w.read(w.as(key, nil, 200, "POST", births+"/exists", `{"query":{"content":{"Name":"Bold"}}}`)); o.get("answer", "status") != false {
		t.Error("a record outside of the filter is there")
	}
	w.as(key, nil, 404, "GET", births+"/"+south+"/readValue/Name.json", "")
	w.as(key, nil, 404, "GET", births+"/"+north+"/readValue/Weight.json", "")
	w.as(key, nil, 404, "DELETE", births+"/"+south+"/delete", "")
	w.as(key, nil, 403, "PUT", births+"/update", `{"query":{"content":{"Name":"Bat"}},"write":{"content":{"District":"South"}}}`)
	w.as(key, nil, 403, "POST", births+"/updateOrCreate", `{"query":{"content":{"Name":"Bat"}},"write":{"content":{"District":"South"}}}`)
	w.as(key, nil, 404, "GET", "/v1/databases/births", "")
	// What it may not see does not get lost by its writing.
	w.as(key, nil, 200, "PUT", births+"/update", `{"query":{"content":{"Name":"Bat"}},"write":{"content":{"Name":"Bataa"}}}`)
	if o := w.do(200, "POST", births+"/read", `{"query":{"content":{"Name":"Bataa"}}}`); o.get("content", "Weight") != 3.0 || o.str("content", "Mother") != "AA00000001" {
		t.Errorf("the record is now %v", o)
	}

	// A service of its own, and one that is hidden.
	w.do(200, "PUT", "/v1/databases/births/services/names", `{"kind":"list","fields":["Name"]}`)
	if o := w.do(200, "POST", births+"/custom/names", `{}`); o.len("results") != 2 || o.get("results", 0, "Mother") != nil {
		t.Errorf("the service answers %v", o)
	}
	w.do(200, "PUT", "/v1/databases/births/services/data-exists", `{"visible":false}`)
	w.do(404, "POST", births+"/exists", `{"query":{"content":{"Name":"Bold"}}}`)

	// Anyone sees what is not personal, of an open database only.
	w.as("", nil, 401, "GET", births, "")
	w.do(400, "PUT", "/v1/databases/births/grants/anyone", `{"services":["data-create"]}`)
	w.do(200, "PUT", "/v1/databases/births/grants/anyone", `{"services":["data-list"]}`)
	if o := w.read(w.as("", nil, 200, "GET", births, "")); o.get("results", 0, "Name") != nil || o.str("results", 0, "District") != "North" {
		t.Errorf("anyone sees %v", o)
	}
	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","classification":"restricted"}`)
	w.as("", nil, 401, "GET", births, "")
}

func TestAllServicesAreNotTheDatabaseItself(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", `,"District":"South","Weight":3`)
	c, key := w.Key(permData, permManage, permAudit)
	path := "/v1/databases/births/grants/client:" + c.ID
	w.do(200, "PUT", path, `{"services":["*"],"fields":["ID","District"],"filter":{"field":"District","logic":"==","value":"North"}}`)
	w.as(key, nil, 200, "GET", births, "")
	// It does not take its limits off, or read around them.
	w.as(key, nil, 404, "PUT", path, `{"services":["*","manage"]}`)
	w.as(key, nil, 404, "PUT", "/v1/databases/births/key", `{}`)
	w.as(key, nil, 404, "GET", "/v1/databases/births", "")
	if o := w.read(w.as(key, nil, 200, "GET", "/v1/databases/births/log?action=create", "")); o.len("log") != 1 || o.get("log", 0, "changes") != nil {
		t.Errorf("the log tells what was changed: %v", o)
	}
	w.do(200, "PUT", path, `{"services":["*","manage"]}`)
	w.as(key, nil, 200, "GET", "/v1/databases/births", "")
	// Whoever made a database manages it.
	w.as(key, nil, 201, "POST", "/v1/databases", `{"code":"mine","name":"Mine","schema":{"type":"object","properties":{"A":{"type":"string"}}}}`)
	w.as(key, nil, 200, "POST", "/v1/databases/mine/publish", `{}`)
}

func TestEventsAreForWhoReadsTheWholeDatabase(t *testing.T) {
	w := newWorld(t)
	system := func(grant string) string {
		t.Helper()
		c, key := w.Key(permData, blocksdk.PermWebhooks)
		w.do(200, "PUT", "/v1/databases/births/grants/client:"+c.ID, grant)
		w.as(key, nil, 201, "POST", "/webhooks", `{"url":"https://example.mn/hook","events":["record.changed","database.published"]}`)
		return c.ID
	}
	listing, all := system(`{"services":["data-list"]}`), system(`{"services":["*"]}`)
	both, manager := system(`{"services":["data-list","data-read"]}`), system(`{"services":["manage"]}`)
	some := system(`{"services":["*"],"filter":{"field":"District","logic":"==","value":"South"}}`)
	check := func(want ...string) {
		t.Helper()
		for name, id := range map[string]string{"listing": listing, "all": all, "both": both, "manager": manager, "some": some} {
			n := w.count(`SELECT count(*) FROM block_deliveries d JOIN block_subscriptions s ON s.id = d.subscription_id WHERE s.client_id::text = $1`, id)
			if (n > 0) != slices.Contains(want, name) {
				t.Errorf("%s was told %d times", name, n)
			}
		}
		if _, err := w.DB().Exec(context.Background(), `DELETE FROM block_deliveries`); err != nil {
			t.Fatal(err)
		}
	}
	told := func(want ...string) {
		t.Helper()
		w.birth("Bat", "AA00000001", `,"District":"South"`)
		check(want...)
	}
	const north = `{"filter":{"field":"District","logic":"==","value":"North"}}`
	told("listing", "all", "both", "manager")
	w.do(200, "PUT", "/v1/databases/births/services/data-list", north)
	told("all", "both", "manager")
	w.do(200, "PUT", "/v1/databases/births/services/data-read", north)
	told("manager")
	// That there is a new version says nothing of a record.
	w.do(200, "PUT", "/v1/databases/births/schema", strings.Replace(string(encode(w.do(200, "GET", "/v1/databases/births/schema", ""))), `"properties":{`, `"properties":{"New":{"type":"string"},`, 1))
	w.do(200, "POST", "/v1/databases/births/publish", `{}`)
	check("listing", "all", "both", "manager")
	w.do(200, "PUT", "/v1/databases/births/services/data-read", `{"visible":false}`)
	told("manager")
	w.do(200, "PUT", "/v1/databases/births/services/data-list", `{"fields":["ID"]}`)
	told("listing", "all", "both", "manager")
}

func TestADatabaseIsNotMadeInAPersonsName(t *testing.T) {
	w := newWorld(t)
	w.people["hers"] = "AA00000001 registries"
	hers := headers{headerPerson: "hers"}
	const schema = `"schema":{"type":"object","properties":{"Note":{"type":"string"}}}}`
	w.as(w.key, hers, 400, "POST", "/v1/databases", `{"code":"case7","name":"Case",`+schema)
	w.as(w.key, hers, 400, "POST", "/database/modify", `{"code":"case7","catalogName":"Case",`+schema)
	if n := w.count(`SELECT count(*) FROM databases WHERE code = 'case7'`); n != 0 {
		t.Error("the database is there")
	}
	w.do(201, "POST", "/v1/databases", `{"code":"case7","name":"Case",`+schema)
	w.as(w.key, hers, 404, "GET", "/v1/databases/case7", "")
}

func TestAnyoneNeverWrites(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"news","name":"News","classification":"open","schema":{"type":"object","properties":{"No":{"type":"string","primaryKey":true},"Text":{"type":"string"}}}}`)
	w.do(200, "POST", "/v1/databases/news/publish", `{}`)
	w.do(200, "PUT", "/v1/databases/news/services/front", `{"kind":"list"}`)
	w.do(200, "PUT", "/v1/databases/news/grants/anyone", `{"services":["front","data-list","data-schema"]}`)
	_, key := w.Key(permData)
	w.as("", nil, 200, "POST", "/data/news/1.0/custom/front", `{}`)
	// The service is made another one, of the same name.
	w.do(200, "PUT", "/v1/databases/news/services/front", `{"kind":"create"}`)
	const content = `{"write":{"content":{"No":"1","Text":"by nobody"}}}`
	w.as("", nil, 403, "POST", "/data/news/1.0/custom/front", content)
	w.as(key, nil, 403, "POST", "/data/news/1.0/custom/front", content)
	if o := w.read(w.as("", nil, 200, "GET", "/data/news/1.0/openapi.json", "")); len(o.get("paths").(map[string]any)) != 2 {
		t.Errorf("anyone is told of %v", o.get("paths"))
	}
	w.do(200, "POST", "/data/news/1.0/custom/front", content)
	w.as("", nil, 200, "GET", "/data/news/1.0", "")
}

func TestAMaskedGroupIsNotSearched(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"homes","name":"Homes","schema":{"type":"object","properties":{"No":{"type":"string","primaryKey":true},
		"Home":{"type":"object","properties":{"Street":{"type":"string"},"Phone":{"type":"string"},"Flat":{"type":"object","properties":{"Door":{"type":"string"}}}}}}}}`)
	w.do(200, "POST", "/v1/databases/homes/publish", `{}`)
	w.do(200, "POST", "/data/homes/1.0/create", `{"write":{"content":{"No":"1","Home":{"Street":"Peace","Phone":"99112233","Flat":{"Door":"17a"}}}}}`)
	c, limited := w.Key(permData)
	w.do(200, "PUT", "/v1/databases/homes/grants/client:"+c.ID, `{"services":["data-list","data-exists"],"masked":["Home"]}`)
	c, all := w.Key(permData)
	w.do(200, "PUT", "/v1/databases/homes/grants/client:"+c.ID, `{"services":["*"]}`)
	try := func(key string) {
		t.Helper()
		if o := w.read(w.as(key, nil, 200, "GET", "/data/homes/1.0", "")); o.str("results", 0, "Home") != "••••" || o.str("results", 0, "No") != "1" {
			t.Errorf("shown is %v", o)
		}
		for _, query := range []string{"filter=Home/Phone&search=9.*", "query.Home/Phone=99112233", "orderBy=Home/Phone", "filter=Home/Flat/Door&search=1.*"} {
			w.as(key, nil, 400, "GET", "/data/homes/1.0?"+query, "")
		}
		for _, search := range []string{"99112233", "Peace", "9911.*", "17a"} {
			if o := w.read(w.as(key, nil, 200, "GET", "/data/homes/1.0?search="+search, "")); o.get("count") != 0.0 {
				t.Errorf("%s is found", search)
			}
		}
		w.as(key, nil, 400, "POST", "/data/homes/1.0/exists", `{"query":{"content":{"Home":{"Phone":"99112233"}}}}`)
	}
	try(limited)
	// The same when it is the service that masks it.
	w.do(200, "PUT", "/v1/databases/homes/services/data-list", `{"masked":["Home"]}`)
	w.do(200, "PUT", "/v1/databases/homes/services/data-exists", `{"masked":["Home"]}`)
	try(all)
}

func TestAPersonSeesTheirOwn(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", "")
	w.birth("Bold", "AA00000002", "")
	w.people["hers"], w.people["signing"] = "AA00000001 registries", "AA00000001 esignature"
	_, portal := w.Key(permData)
	hers := headers{headerPerson: "hers"}
	w.as(portal, hers, 404, "GET", births, "")
	w.do(200, "PUT", "/v1/databases/births/grants/people", `{"services":["data-list","data-create"],"own":true}`)
	if o := w.read(w.as(portal, hers, 200, "GET", births, "")); o.get("count") != 1.0 || o.str("results", 0, "Name") != "Bat" {
		t.Errorf("she sees %v", o)
	}
	w.as(portal, headers{headerPerson: "signing"}, 401, "GET", births, "")
	w.as(portal, headers{headerPerson: "nobody's"}, 401, "GET", births, "")
	w.as(portal, hers, 200, "POST", births+"/create", `{"write":{"content":{"Name":"Tuya","Mother":"AA00000001"}}}`)
	w.as(portal, hers, 403, "POST", births+"/create", `{"write":{"content":{"Name":"Tuya","Mother":"AA00000002"}}}`)

	// Who has read it.
	officer := headers{headerReader: "BB00000009", headerName: "Officer Nine", headerBasis: "Case 7", "Information-Mediator-Client": "MN/GOV/1001/clinic"}
	w.as(w.key, officer, 200, "POST", births+"/read", `{"query":{"content":{"Name":"Bat"}}}`)
	w.as(w.key, officer, 200, "POST", births+"/read", `{"query":{"content":{"Name":"Bold"}}}`)
	var usage []object
	if err := json.Unmarshal(w.as(portal, hers, 200, "GET", "/v1/me/usage", "").Body.Bytes(), &usage); err != nil {
		t.Fatal(err)
	}
	last := usage[0]
	if last.str("readerId") != "BB00000009" || last.str("readerInitials") != "O.N." || last.str("readerInstitutionId") != "MN/GOV/1001" || last.str(references, 0, "ReferenceID") != "Case 7" ||
		last.str("databaseId") != "births" || !slices.Contains(last.get("fields").([]any), any("Mother")) {
		t.Errorf("the last reading is %v", last)
	}
	for _, u := range usage[1:] {
		if u.str(references, 0, "ReferenceID") == "Case 7" {
			t.Error("the reading of another's record is among hers")
		}
	}
	w.as(portal, nil, 401, "GET", "/v1/me/usage", "")
	var again []object
	if err := json.Unmarshal(w.as(w.key, nil, 200, "GET", "/data/MyPersonalDataUsage/1.0?userID=aa00000001&DatabaseID=births", "").Body.Bytes(), &again); err != nil || len(again) != len(usage) {
		t.Errorf("GovStack's address says %d, not %d: %v", len(again), len(usage), err)
	}
	w.do(400, "GET", "/data/MyPersonalDataUsage/1.0?userID=...&DatabaseID=births", "")
	w.do(400, "GET", "/data/myPersonalDataUsage?userId=AA00000001&databaseId=...", "")

	// A database can ask that every reader is named.
	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","requireReader":true,"requireBasis":true}`)
	w.do(400, "GET", births, "")
	w.as(w.key, officer, 200, "GET", births, "")
}

func TestSecretsAreForTheKey(t *testing.T) {
	w := newWorld(t)
	key := w.do(200, "PUT", "/v1/databases/births/key", `{}`).str("key")
	w.birth("Bat", "AA00000001", `,"Diagnosis":"influenza","Visits":[{"Day":"2026-01-01","Note":"cough"}]`)
	if n := w.count(`SELECT (SELECT count(*) FROM records WHERE data::text ~ 'influenza|cough' OR words::text ~ 'influenza|cough') + (SELECT count(*) FROM log WHERE log::text ~ 'influenza|cough|AA00000001')`); n != 0 {
		t.Error("a secret is in the database in plain")
	}
	const query = `{"query":{"content":{"Name":"Bat"}}}`
	if o := w.do(200, "POST", births+"/read", query); o.get("content", "Diagnosis") != nil || o.str("content", "Visits", 0, "Day") != "2026-01-01" || o.get("content", "Visits", 0, "Note") != nil {
		t.Errorf("without the key: %v", o)
	}
	shown := func(key string) {
		t.Helper()
		if o := w.read(w.as(w.key, headers{headerKey: key}, 200, "POST", births+"/read", query)); o.str("content", "Diagnosis") != "influenza" || o.str("content", "Visits", 0, "Note") != "cough" {
			t.Errorf("with the key: %v", o)
		}
	}
	shown(key)
	w.as(w.key, headers{headerKey: strings.Repeat("x", 40)}, 403, "POST", births+"/read", query)
	// A write of something else leaves it, and another key opens what the old did.
	w.do(200, "PUT", births+"/update", `{"query":{"content":{"Name":"Bat"}},"write":{"content":{"Weight":3}}}`)
	shown(key)
	other := w.do(200, "PUT", "/v1/databases/births/key", `{}`).str("key")
	shown(other)
	w.as(w.key, headers{headerKey: key}, 403, "POST", births+"/read", query)
}

func TestASchemaGrows(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", `,"District":"North"`)
	s := w.do(200, "GET", "/v1/databases/births/schema?version=1.0", "")
	properties := s.get("properties").(map[string]any)
	properties["FullName"] = properties["Name"] // another name for the same field
	delete(properties, "Name")
	delete(properties, "Weight")
	properties["Nick"] = map[string]any{"type": "string", "unique": true}
	s["required"] = []string{"FullName", "Mother"}
	w.do(409, "POST", "/v1/databases/births/publish", `{}`) // nothing has changed yet
	o := w.do(200, "PUT", "/v1/databases/births/schema", string(encode(s)))
	if o.len("changes") < 3 {
		t.Errorf("the changes are %v", o.get("changes"))
	}
	w.do(409, "POST", "/v1/databases/births/publish", `{}`)
	if o := w.do(200, "POST", "/v1/databases/births/publish", `{"acceptBreaking":true}`); o.str("versions", 0, "version") != "2.0" {
		t.Errorf("the new version is %v", o.get("versions", 0))
	}
	if o := w.do(200, "GET", "/data/births/latest", ""); o.str("results", 0, "FullName") != "Bat" {
		t.Errorf("the new version reads %v", o)
	}
	w.do(200, "PUT", "/data/births/2.0/update", `{"query":{"content":{"FullName":"Bat"}},"write":{"content":{"Nick":"B","FullName":"Bataa"}}}`)
	if o := w.do(200, "GET", births, ""); o.str("results", 0, "Name") != "Bataa" {
		t.Errorf("the old version reads %v", o)
	}
	w.do(409, "POST", "/data/births/2.0/create", `{"write":{"content":{"FullName":"Bold","Mother":"AA00000002","Nick":"B"}}}`)
	w.do(200, "PUT", "/v1/databases/births/versions/1.0", `{"disabled":true}`)
	w.do(403, "GET", births, "")
	w.do(204, "DELETE", "/v1/databases/births/versions/1.0", "")
	w.do(404, "GET", births, "")
	w.do(409, "DELETE", "/v1/databases/births/versions/2.0", "")
	yaml := w.as(w.key, nil, 200, "GET", "/v1/databases/births/schema?format=yaml", "").Body.String()
	w.as(w.key, headers{"Content-Type": "application/yaml"}, 200, "PUT", "/v1/databases/births/schema", yaml)

	// A type that changes is another field.
	properties["Nick"] = map[string]any{"type": "integer", "id": w.do(200, "GET", "/v1/databases/births/schema", "").get("properties", "Nick", "id")}
	w.do(400, "PUT", "/v1/databases/births/schema", string(encode(s)))
	// Values that are there twice already cannot become unique.
	w.do(200, "POST", "/data/births/2.0/create", `{"write":{"content":{"FullName":"Bataa","Mother":"AA00000002"}}}`)
	properties["Nick"] = map[string]any{"type": "string", "unique": true}
	properties["FullName"].(map[string]any)["unique"] = true
	w.do(200, "PUT", "/v1/databases/births/schema", string(encode(s)))
	w.do(409, "POST", "/v1/databases/births/publish", `{"acceptBreaking":true}`)
}

func TestOnlyAWholeListIsReadOnly(t *testing.T) {
	w := newWorld(t)
	schema := func(list, line string) string {
		return `{"type":"object","properties":{"Lines":{"type":"array"` + list + `,"items":{"type":"object","properties":{"Paid":{"type":"boolean"` + line + `},"In":{"type":"object","properties":{"Sum":{"type":"number"}}}}}}}}`
	}
	if o := w.do(400, "POST", "/v1/databases", `{"code":"bills","name":"Bills","schema":`+schema("", `,"readOnly":true`)+`}`); !strings.Contains(o.str("error"), "Lines/Paid") {
		t.Errorf("it says %v", o)
	}
	w.do(201, "POST", "/v1/databases", `{"code":"bills","name":"Bills","schema":`+schema(`,"readOnly":true`, "")+`}`)
	w.do(200, "POST", "/v1/databases/bills/publish", `{}`)
	w.do(400, "POST", "/data/bills/1.0/create", `{"write":{"content":{"Lines":[{"Paid":true}]}}}`)
}

func TestWhatBecamePersonalIsSoInEveryVersion(t *testing.T) {
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1") // the address outside is this test
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"shops","name":"Shops","classification":"open","schema":{"type":"object","properties":{"No":{"type":"string","primaryKey":true},"Owner":{"type":"string"},"Pin":{"type":"string"},
		"Shop":{"type":"object","properties":{"Phone":{"type":"string"},"City":{"type":"string"}}},"Staff":{"type":"array","items":{"type":"object","properties":{"Name":{"type":"string"},"Job":{"type":"string"}}}}}}}`)
	key := w.do(200, "PUT", "/v1/databases/shops/key", `{}`).str("key")
	w.do(200, "POST", "/v1/databases/shops/publish", `{}`)
	var sent []object
	outside := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body object
		_ = json.NewDecoder(r.Body).Decode(&body)
		sent = append(sent, body)
	}))
	defer outside.Close()
	w.do(200, "PUT", "/v1/databases/shops/automations/send", `{"enabled":true,"everySeconds":10,"url":"`+outside.URL+`","map":{"no":"{No}","pin":"{Pin}"}}`)
	w.do(200, "PUT", "/v1/databases/shops/grants/anyone", `{"services":["data-list"]}`)
	w.do(200, "PUT", "/v1/databases/shops/schema", `{"type":"object","properties":{"No":{"type":"string","primaryKey":true},"Owner":{"type":"string","personalDataId":true},"Pin":{"type":"string","secret":true},
		"Shop":{"type":"object","properties":{"Phone":{"type":"string","personalData":true},"City":{"type":"string"}}},"Staff":{"type":"array","items":{"type":"object","properties":{"Name":{"type":"string","personalData":true},"Job":{"type":"string"}}}}}}`)
	told := map[string]any{}
	for _, c := range w.do(200, "GET", "/v1/databases/shops/changes", "").get("changes").([]any) {
		told[c.(map[string]any)["field"].(string)] = c.(map[string]any)["change"]
	}
	if told["Owner"] != "now personal data" || told["Shop/Phone"] != "now personal data" || told["Pin"] != "now secret" {
		t.Errorf("the changes are %v", told)
	}
	w.do(200, "POST", "/v1/databases/shops/publish", `{"acceptBreaking":true}`)
	w.do(200, "POST", "/data/shops/2.0/create", `{"write":{"content":{"No":"1","Owner":"AA00000001","Pin":"1234","Shop":{"Phone":"99112233","City":"Khovd"},"Staff":[{"Name":"Bat","Job":"cook"}]}}}`)

	for _, version := range []string{"1.0", "2.0"} {
		at := "/data/shops/" + version
		one := object(w.read(w.as("", nil, 200, "GET", at, "")).get("results", 0).(map[string]any))
		if one.get("Owner") != nil || one.get("Pin") != nil || one.get("Shop", "Phone") != nil || one.get("Staff", 0, "Name") != nil ||
			one.str("No") != "1" || one.str("Shop", "City") != "Khovd" || one.str("Staff", 0, "Job") != "cook" {
			t.Errorf("anyone sees %v of %s", one, version)
		}
		w.as("", nil, 400, "GET", at+"?filter=Owner&search=AA.*", "")
		// Who has a key sees the owner, the log says so, and the pin is for the key.
		if o := w.do(200, "GET", at, ""); o.str("results", 0, "Owner") != "AA00000001" || o.get("results", 0, "Pin") != nil {
			t.Errorf("a system sees %v of %s", o, version)
		}
		if o := w.do(200, "GET", "/v1/databases/shops/log?action=read&limit=1", ""); !slices.Contains(o.get("log", 0, "fields").([]any), any("Owner")) {
			t.Errorf("the log of %s says %v", version, o)
		}
		if o := w.read(w.as(w.key, headers{headerKey: key}, 200, "GET", at, "")); o.str("results", 0, "Pin") != "1234" {
			t.Errorf("with the key: %v of %s", o, version)
		}
	}
	w.do(200, "PUT", "/data/shops/1.0/update", `{"query":{"content":{"No":"1"}},"write":{"content":{"Pin":"4321"}}}`)
	if o := w.read(w.as(w.key, headers{headerKey: key}, 200, "GET", "/data/shops/2.0", "")); o.str("results", 0, "Pin") != "4321" {
		t.Errorf("after a write by the old version: %v", o)
	}
	if err := w.g.automate(context.Background()); err != nil || len(sent) != 1 || sent[0].str("no") != "1" || sent[0].get("pin") != nil {
		t.Errorf("sent %v: %v", sent, err)
	}
}

func TestLinksHold(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"shots","name":"Shots","schema":{"type":"object","properties":{
		"Child":{"type":"string","link":{"database":"births","field":"ID","onDelete":"cascade"}},"What":{"type":"string"}}}}`)
	w.do(200, "POST", "/v1/databases/shots/publish", `{}`)
	w.do(201, "POST", "/v1/databases", `{"code":"cards","name":"Cards","schema":{"type":"object","properties":{"Children":{"type":"array","items":{"type":"string"},"link":{"database":"births","field":"ID"}}}}}`)
	w.do(200, "POST", "/v1/databases/cards/publish", `{}`)
	w.birth("Bat", "AA00000001", "")
	w.birth("Bold", "AA00000001", "")
	w.do(400, "POST", "/data/shots/1.0/create", `{"write":{"content":{"Child":"MCTS99"}}}`)
	w.do(200, "POST", "/data/shots/1.0/create", `{"write":{"content":{"Child":"MCTS31"}}}`)
	card := w.do(200, "POST", "/data/cards/1.0/create", `{"write":{"content":{"Children":["MCTS31","MCTS32"]}}}`).str("content", keyRecord)
	w.do(409, "DELETE", births+"/MCTS31/delete", "")
	if w.count(`SELECT count(*) FROM records`) != 4 {
		t.Error("something was deleted with what was not")
	}
	w.do(204, "DELETE", "/data/cards/1.0/"+card+"/delete", "")
	w.do(204, "DELETE", births+"/MCTS31/delete", "")
	if n := w.count(`SELECT count(*) FROM records`); n != 1 {
		t.Errorf("%d records are left", n)
	}
	w.do(201, "POST", "/v1/databases", `{"code":"bad","name":"Bad","schema":{"type":"object","properties":{"X":{"type":"string","link":{"database":"births","field":"Name"}}}}}`)
	w.do(409, "POST", "/v1/databases/bad/publish", `{}`)
}

func TestALinkIsForWhoMaySearchTheField(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"cars","name":"Cars","schema":{"type":"object","properties":{"Plate":{"type":"string","primaryKey":true},"District":{"type":"string"},"Vin":{"type":"string","unique":true},"Pin":{"type":"string","unique":true,"secret":true}}}}`)
	w.do(200, "PUT", "/v1/databases/cars/key", `{}`)
	w.do(200, "POST", "/v1/databases/cars/publish", `{}`)
	c, key := w.Key(permData, permManage)
	n := 0
	link := func(status int, field, grant string) {
		t.Helper()
		w.do(200, "PUT", "/v1/databases/cars/grants/client:"+c.ID, grant)
		n++
		w.as(key, nil, 201, "POST", "/v1/databases", fmt.Sprintf(`{"code":"mine%d","name":"Mine","schema":{"type":"object","properties":{"Car":{"type":"string","link":{"database":"cars","field":%q}}}}}`, n, field))
		w.as(key, nil, status, "POST", fmt.Sprintf("/v1/databases/mine%d/publish", n), `{}`)
	}
	link(200, "Plate", `{"services":["data-exists"]}`)
	link(200, "Vin", `{"services":["*"],"fields":["Vin"]}`)
	link(409, "Vin", `{"services":["data-exists"],"fields":["Plate"]}`)
	link(409, "Vin", `{"services":["data-exists"],"masked":["Vin"]}`)
	link(409, "Pin", `{"services":["data-exists"]}`)
	link(409, "Plate", `{"services":["data-exists"],"filter":{"field":"District","logic":"==","value":"North"}}`)
	link(409, "Plate", `{"services":["data-list"]}`)
	// What the service itself does not tell.
	w.do(200, "PUT", "/v1/databases/cars/services/data-exists", `{"fields":["Plate"]}`)
	link(200, "Plate", `{"services":["data-exists"]}`)
	link(409, "Vin", `{"services":["data-exists"]}`)
	w.do(204, "DELETE", "/v1/databases/cars/services/data-exists", "")
	link(409, "Plate", `{"services":["*"]}`)
	// Who manages the other database links to what they want.
	link(200, "Vin", `{"services":["*","manage"]}`)
	w.do(201, "POST", "/v1/databases", `{"code":"own","name":"Own","schema":{"type":"object","properties":{"Car":{"type":"string","link":{"database":"cars","field":"Vin"}}}}}`)
	w.do(200, "POST", "/v1/databases/own/publish", `{}`)
}

func TestTheLogIsAChain(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	id := w.birth("Bat", "AA00000001", `,"Diagnosis":"flu"`)
	w.do(200, "PUT", births+"/update", `{"query":{"content":{"Name":"Bat"}},"write":{"content":{"Name":"Bataa","Diagnosis":"cold"}}}`)
	if err := w.g.chain(ctx); err != nil {
		t.Fatal(err)
	}
	o := w.do(200, "GET", "/v1/log/verify", "")
	if o.get("valid") != true || o.get("waiting") != 0.0 {
		t.Fatalf("verify says %v", o)
	}
	head := fmt.Sprintf("?after=%v&chain=%s", o.get("head", "position"), o.str("head", "chain"))
	o = w.do(200, "GET", "/v1/databases/births/log?record="+id, "")
	if o.len("log") != 2 || o.len("log", 0, "changes") != 2 {
		t.Fatalf("the log of the record is %v", o)
	}
	for i := range 2 {
		c := object(o.get("log", 0, "changes", i).(map[string]any))
		if c.str("field") == "Name" && (c.str("before") != "Bat" || c.str("after") != "Bataa") || c.str("field") == "Diagnosis" && (c.get("secret") != true || c.get("after") != nil) {
			t.Errorf("the change is %v", c)
		}
	}
	// An auditor is told which fields, not what was in them.
	_, auditor := w.Key(permAudit)
	if o := w.read(w.as(auditor, nil, 200, "GET", "/v1/databases/births/log?record="+id, "")); o.get("log", 0, "changes") != nil || o.len("log", 0, "fields") != 2 {
		t.Errorf("the auditor sees %v", o)
	}

	// Erasing takes what was there away and leaves the chain whole.
	w.do(204, "POST", "/v1/databases/births/records/"+id+"/erase", "")
	if n := w.count(`SELECT count(*) FROM records`) + w.count(`SELECT count(*) FROM log WHERE change_sealed IS NOT NULL`); n != 0 {
		t.Errorf("%d things are left of the record", n)
	}
	if err := w.g.chain(ctx); err != nil {
		t.Fatal(err)
	}
	if o := w.do(200, "GET", "/v1/log/verify"+head, ""); o.get("valid") != true || o.get("checked") == 0.0 {
		t.Errorf("after the erasure: %v", o)
	}
	if o := w.do(200, "GET", "/v1/log/verify", ""); o.get("valid") != true {
		t.Errorf("after the erasure: %v", o)
	}
	for _, sql := range []string{`DELETE FROM log`, `UPDATE log SET actor = 'x'`, `UPDATE log SET chain = '\x00'`, `TRUNCATE log`} {
		if _, err := w.DB().Exec(ctx, sql); err == nil {
			t.Errorf("%s went through", sql)
		}
	}
	// Whoever has the database can take the trigger off, and is found out.
	if _, err := w.DB().Exec(ctx, `ALTER TABLE log DISABLE TRIGGER log_append_only; UPDATE log SET actor = 'x' WHERE position = 2`); err != nil {
		t.Fatal(err)
	}
	if o := w.do(200, "GET", "/v1/log/verify", ""); o.get("valid") != false || o.get("wrong", 0, "position") != 2.0 {
		t.Errorf("a changed line passes: %v", o)
	}
}

func TestFiles(t *testing.T) {
	w := newWorld(t)
	send := func(kind string) string {
		t.Helper()
		return fmt.Sprint(w.do(201, "POST", births+"/files", `{"name":"цаас.pdf","type":"`+kind+`","content":"`+base64.StdEncoding.EncodeToString([]byte("%PDF-1.7 paper"))+`"}`).get(keyFile))
	}
	pdf, text, other := send("application/pdf"), send("text/plain"), send("application/pdf")
	w.do(404, "GET", births+"/files/"+pdf, "")
	w.do(400, "POST", births+"/create", `{"write":{"content":{"Name":"Bat","Mother":"AA00000001","Paper":{"$documentId":`+text+`}}}}`)
	id := w.birth("Bat", "AA00000001", `,"Paper":{"$documentId":`+pdf+`}`)
	o := w.do(200, "POST", births+"/read", `{"query":{"content":{"Name":"Bat"}}}`)
	if o.str("content", "Paper", "url") != births+"/files/"+pdf || o.str("content", "Paper", "originalName") != "цаас.pdf" {
		t.Fatalf("the file is %v", o.get("content", "Paper"))
	}
	if rec := w.as(w.key, nil, 200, "GET", o.str("content", "Paper", "url"), ""); rec.Body.String() != "%PDF-1.7 paper" || !strings.HasPrefix(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Errorf("the file answers %v %s", rec.Header(), rec.Body)
	}
	if w.count(`SELECT count(*) FROM files WHERE position('paper'::bytea IN sealed) > 0`) != 0 {
		t.Error("the file is kept in plain")
	}
	// Another's file, and one of another record, cannot be taken.
	w.do(400, "POST", births+"/create", `{"write":{"content":{"Name":"Bold","Mother":"AA00000001","Paper":{"$documentId":`+pdf+`}}}}`)
	w.as(w.client(`{"services":["*"]}`), nil, 400, "POST", births+"/create", `{"write":{"content":{"Name":"Bold","Mother":"AA00000001","Paper":{"$documentId":`+other+`}}}}`)
	w.as(w.client(`{"services":["*"],"fields":["Name"]}`), nil, 404, "GET", births+"/files/"+pdf, "")
	w.do(200, "PUT", births+"/update", `{"query":{"content":{"$recordId":"`+id+`"}},"write":{"content":{"Paper":{"$documentId":`+other+`}}}}`)
	if n := w.count(`SELECT count(*) FROM files WHERE id::text = $1`, pdf); n != 0 {
		t.Error("the file that was replaced is still there")
	}
}

func TestAWorkbookIsReadByItsColumns(t *testing.T) {
	w := newWorld(t)
	// workbook has a heading, and rows with the cells at these places.
	workbook := func(heading map[string]string, rows int, cells map[string]string) string {
		book := excelize.NewFile()
		var plain bytes.Buffer
		if err := book.Write(&plain); err != nil {
			t.Fatal(err)
		}
		in, err := zip.NewReader(bytes.NewReader(plain.Bytes()), int64(plain.Len()))
		if err != nil {
			t.Fatal(err)
		}
		var file bytes.Buffer
		out := zip.NewWriter(&file)
		line := func(to io.Writer, n int, cells map[string]string) {
			_, _ = fmt.Fprintf(to, `<row r="%d">`, n)
			for _, column := range slices.SortedFunc(maps.Keys(cells), func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) }) {
				_, _ = fmt.Fprintf(to, `<c r="%s%d" t="inlineStr"><is><t>%s</t></is></c>`, column, n, cells[column])
			}
			_, _ = fmt.Fprint(to, `</row>`)
		}
		for _, f := range in.File {
			to, err := out.Create(f.Name)
			if err != nil {
				t.Fatal(err)
			}
			if f.Name == "xl/worksheets/sheet1.xml" {
				_, _ = fmt.Fprint(to, `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
				line(to, 1, heading)
				for i := range rows {
					line(to, i+2, cells)
				}
				_, _ = fmt.Fprint(to, `</sheetData></worksheet>`)
				continue
			}
			from, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(to, from)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(file.Bytes())
	}
	send := func(status int, content string) object {
		t.Helper()
		return w.do(status, "POST", "/v1/databases/births/import", `{"format":"xlsx","content":"`+content+`"}`)
	}
	// Columns without a name are left out, wherever they are.
	if o := send(200, workbook(map[string]string{"B": "Name", "AZ": "Mother", "XFD": "Weight"}, 2, map[string]string{"A": "a note", "B": "Bat", "C": "?", "AZ": "AA00000001", "XFD": "3"})); o.get("created") != 2.0 {
		t.Errorf("imported %v", o)
	}
	if o := w.do(200, "GET", births, ""); o.str("results", 1, "Name") != "Bat" || o.str("results", 1, "Mother") != "AA00000001" || o.get("results", 1, "Weight") != 3.0 {
		t.Errorf("the records are %v", o)
	}
	if o := send(400, workbook(map[string]string{"A": "Name", "B": "Mother", "C": "Other"}, 1, map[string]string{"A": "Bat"})); !strings.Contains(o.str("error"), "Other") {
		t.Errorf("a column that is no field: %v", o)
	}
	many := map[string]string{}
	for i := range 40 {
		column, err := excelize.ColumnNumberToName(i + 1)
		if err != nil {
			t.Fatal(err)
		}
		many[column] = "Name"
	}
	if o := send(400, workbook(many, 1, map[string]string{"A": "Bat"})); !strings.Contains(o.str("error"), "twice") {
		t.Errorf("a column that is there forty times: %v", o)
	}

	// A row that has only its last cell is as wide as a sheet can be.
	content, err := base64.StdEncoding.DecodeString(workbook(map[string]string{"A": "Name"}, 2000, map[string]string{"XFD": "1"}))
	if err != nil {
		t.Fatal(err)
	}
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapSys >> 20
	}
	before := heap()
	if rows, err := readTable("xlsx", content, []column{{name: "Name", path: []string{"Name"}, Field: &Field{Type: "string"}}}); err != nil || len(rows) != 0 {
		t.Errorf("there are %d records: %v", len(rows), err)
	}
	if after := heap(); after > before+100 {
		t.Errorf("a workbook of %d bytes took %d MB", len(content), after-before)
	}
}

func TestAFileIsThePersonsWhoSentIt(t *testing.T) {
	w := newWorld(t)
	w.people["hers"], w.people["his"] = "AA00000001 registries", "AA00000002 registries"
	_, portal := w.Key(permData)
	hers, his := headers{headerPerson: "hers"}, headers{headerPerson: "his"}
	w.do(200, "PUT", "/v1/databases/births/grants/people", `{"services":["data-create","data-upload","data-download"],"own":true}`)
	send := func(who headers) string {
		t.Helper()
		return fmt.Sprint(w.read(w.as(portal, who, 201, "POST", births+"/files", `{"name":"a.pdf","type":"application/pdf","content":"`+base64.StdEncoding.EncodeToString([]byte("%PDF-1.7 paper"))+`"}`)).get(keyFile))
	}
	content := func(mother, file string) string {
		return `{"write":{"content":{"Name":"Tuya","Mother":"` + mother + `","Paper":{"$documentId":` + file + `}}}}`
	}
	file := send(hers)
	w.as(portal, his, 400, "POST", births+"/create", content("AA00000002", file))
	w.as(portal, hers, 200, "POST", births+"/create", content("AA00000001", file))
	w.as(portal, hers, 200, "GET", births+"/files/"+file, "")
	w.as(portal, his, 404, "GET", births+"/files/"+file, "")
	if n := w.count(`SELECT count(*) FROM files WHERE created_by LIKE '%AA0000000%'`); n != 0 {
		t.Error("the person's number is kept in plain")
	}

	// The system that a person sent a file by can write the record for them, and
	// no other can. What it sent itself is no person's.
	file = send(hers)
	w.do(400, "POST", births+"/create", content("AA00000001", file))
	c, err := w.Authenticate(context.Background(), portal)
	if err != nil {
		t.Fatal(err)
	}
	w.do(200, "PUT", "/v1/databases/births/grants/client:"+c.ID, `{"services":["data-create","data-upload"]}`)
	w.as(portal, nil, 200, "POST", births+"/create", content("AA00000001", file))
	w.as(portal, hers, 400, "POST", births+"/create", content("AA00000001", send(nil)))
}

func TestImportAndExport(t *testing.T) {
	w := newWorld(t)
	send := func(status int, format string, content []byte, more string) object {
		t.Helper()
		return w.do(status, "POST", "/v1/databases/births/import", `{"format":"`+format+`","content":"`+base64.StdEncoding.EncodeToString(content)+`"`+more+`}`)
	}
	table := "\ufeffName;Mother;Weight;Place\n=1+1;AA00000001;3.5;\"{\"\"lat\"\":1,\"\"lon\"\":2}\"\nBold;AA00000002;;\n"
	if o := send(200, "csv", []byte(table), `,"dryRun":true`); o.get("created") != 2.0 || w.count(`SELECT count(*) FROM records`) != 0 {
		t.Errorf("the rehearsal says %v", o)
	}
	send(200, "csv", []byte(table), "")
	if o := send(422, "csv", []byte("Name,Mother\nA,AA00000003\nB,x\nC,\n"), ""); o.len("details") != 2 || o.get("details", 0, "row") != 2.0 || o.str("details", 0, "field") != "Mother" {
		t.Errorf("what is wrong is %v", o)
	}
	send(400, "csv", []byte("Name,Other\nA,B\n"), "")
	send(400, "xlsx", []byte("no"), "")
	if n := w.count(`SELECT count(*) FROM records`); n != 2 {
		t.Fatalf("there are %d records", n)
	}

	plain := w.as(w.key, nil, 200, "GET", births+"/export", "").Body.String()
	if !strings.Contains(plain, ",'=1+1,") || !strings.Contains(plain, "3.5") {
		t.Errorf("the CSV is %s", plain)
	}
	book, err := excelize.OpenReader(bytes.NewReader(w.as(w.key, nil, 200, "GET", births+"/export?format=xlsx", "").Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := book.GetRows(book.GetSheetName(0))
	if err != nil || len(rows) != 3 {
		t.Fatalf("the workbook has %v: %v", rows, err)
	}
	// What was exported can be imported: into the same records by their key.
	w.do(200, "PUT", "/v1/databases/births/schema", strings.Replace(string(encode(w.do(200, "GET", "/v1/databases/births/schema", ""))), `"readOnly":true,`, "", 1))
	w.do(200, "POST", "/v1/databases/births/publish", `{"acceptBreaking":true}`)
	if o := send(200, "csv", []byte(plain), `,"update":true`); o.get("updated") != 2.0 {
		t.Errorf("the second import: %v", o)
	}
	if o := w.do(200, "GET", births+"?orderBy=ID", ""); o.str("results", 0, "Name") != "=1+1" || o.get("results", 0, "Place", "lon") != 2.0 {
		t.Errorf("after the second import: %v", o)
	}
}

func TestSharedLinks(t *testing.T) {
	w := newWorld(t)
	id := w.birth("Bat <b>", "AA00000001", `,"District":"North","Diagnosis":"flu"`)
	body := `{"record":"` + id + `","fields":["Name","District"],"hours":2}`
	w.do(409, "POST", "/v1/databases/births/shares", body)
	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","sharing":true}`)
	w.do(400, "POST", "/v1/databases/births/shares", `{"record":"`+id+`","fields":["Diagnosis"],"hours":2}`)
	o := w.do(201, "POST", "/v1/databases/births/shares", body)
	path := strings.TrimPrefix(o.str("url"), "https://registries.example.mn")
	page := w.as("", nil, 200, "GET", path, "").Body.String()
	if !strings.Contains(page, "Bat &lt;b&gt;") || strings.Contains(page, "AA00000001") {
		t.Errorf("the page is %s", page)
	}
	w.as("", nil, 404, "GET", "/share/guess", "")
	w.do(204, "DELETE", "/v1/databases/births/shares/"+o.str("id"), "")
	w.as("", nil, 404, "GET", path, "")
}

func TestWithoutAKeyEachHasALimitOfItsOwn(t *testing.T) {
	t.Setenv(blocksdk.EnvRate, "60") // ten at once
	w := newWorld(t)
	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","classification":"open","sharing":true}`)
	w.do(200, "PUT", "/v1/databases/births/grants/anyone", `{"services":["data-list"]}`)
	id := w.birth("Bat", "AA00000001", "")
	_, key := w.Key(permManage, permData)
	w.as(key, nil, 201, "POST", "/v1/databases", `{"code":"news","name":"News","classification":"open","schema":{"type":"object","properties":{"Text":{"type":"string"}}}}`)
	w.as(key, nil, 200, "POST", "/v1/databases/news/publish", `{}`)
	w.as(key, nil, 200, "PUT", "/v1/databases/news/grants/anyone", `{"services":["data-list"]}`)
	link := func() string {
		t.Helper()
		return strings.TrimPrefix(w.do(201, "POST", "/v1/databases/births/shares", `{"record":"`+id+`","fields":["District"],"hours":2}`).str("url"), "https://registries.example.mn")
	}
	one, other := link(), link()
	// spend asks until it is too much. Another address, as the headers have it,
	// is no way around.
	spend := func(path string) int {
		t.Helper()
		for i := range 30 {
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))
			rec := httptest.NewRecorder()
			w.Router.ServeHTTP(rec, req)
			if rec.Code == 429 {
				return i
			}
		}
		t.Errorf("%s has no limit", path)
		return 0
	}
	spend("/share/guess")
	spend("/data/nothing/1.0")
	w.as("", nil, 200, "GET", one, "")
	w.as("", nil, 200, "GET", births, "")
	spend(one)
	spend(births)
	if n := spend("/data/BIRTHS/1.0"); n > 5 {
		t.Errorf("by another spelling there are %d more", n)
	}
	w.as("", nil, 200, "GET", other, "")
	w.as("", nil, 200, "GET", "/data/news/1.0", "")
}

func TestAutomations(t *testing.T) {
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1") // the address outside is this test
	w := newWorld(t)
	ctx := context.Background()
	w.do(201, "POST", "/v1/databases", `{"code":"names","name":"Names","schema":{"type":"object","properties":{"Key":{"type":"string","primaryKey":true},"Name":{"type":"string"},"Number":{"type":"string","triggers":[{"actions":[{"type":"set-value","value":"N{indexNoByCode}"}],"conditions":[{"logic":"==","value":""}]}]}}}}`)
	w.do(200, "POST", "/v1/databases/names/publish", `{}`)
	w.birth("Bat", "AA00000001", `,"District":"North"`)
	w.birth("Bold", "AA00000001", `,"District":"South"`)
	w.do(400, "PUT", "/v1/databases/births/automations/copy", `{"enabled":true,"everySeconds":10,"database":"names","map":{"Key":"{Diagnosis}"}}`)
	w.do(200, "PUT", "/v1/databases/births/automations/copy", `{"enabled":true,"everySeconds":10,"database":"names","when":{"field":"District","logic":"==","value":"North"},
		"map":{"Key":"{ID}","Name":"{Name} of {Mother}"},"back":{"Name":"Number"}}`)
	run := func() {
		t.Helper()
		if _, err := w.DB().Exec(ctx, `UPDATE automations SET next_at = now(); UPDATE automation_done SET retry_at = now() WHERE retry_at IS NOT NULL`); err != nil {
			t.Fatal(err)
		}
		if err := w.g.automate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	run()
	run() // what was written back is not sent again
	o := w.do(200, "GET", "/data/names/1.0", "")
	if o.get("count") != 1.0 || o.str("results", 0, "Name") != "Bat of AA00000001" {
		t.Fatalf("the other database has %v: %v", o, w.do(200, "GET", "/v1/databases/births/automations", ""))
	}
	if o := w.do(200, "POST", births+"/read", `{"query":{"content":{"ID":"MCTS31"}}}`); !strings.HasPrefix(o.str("content", "Name"), "N") {
		t.Errorf("what came back is %v", o)
	}
	w.do(200, "PUT", births+"/update", `{"query":{"content":{"ID":"MCTS31"}},"write":{"content":{"Mother":"AA00000007"}}}`)
	run()
	if o := w.do(200, "GET", "/data/names/1.0", ""); o.get("count") != 1.0 || !strings.HasSuffix(o.str("results", 0, "Name"), "AA00000007") {
		t.Errorf("after a change: %v", o)
	}

	// To an address outside.
	var got []string
	failing := true
	outside := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var body object
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, r.Header.Get("Authorization")+" "+r.Header.Get("Idempotency-Key")[:8]+" "+body.str("who"))
		if failing {
			rw.WriteHeader(503)
			return
		}
		_, _ = rw.Write([]byte(`{"data":{"district":"South"}}`))
	}))
	defer outside.Close()
	w.do(204, "DELETE", "/v1/databases/births/automations/copy", "")
	w.do(200, "PUT", "/v1/databases/births/automations/send", `{"enabled":true,"everySeconds":10,"url":"`+outside.URL+`","authorization":"Bearer x","when":{"field":"District","logic":"==","value":"North"},
		"map":{"who":"{ID}"},"back":{"District":"data/district"}}`)
	run()
	a := object(w.do(200, "GET", "/v1/databases/births/automations", "").get("automations", 0).(map[string]any))
	if len(got) != 1 || a.get("failed") != 1.0 || !strings.Contains(a.str("lastError"), "503") {
		t.Fatalf("a failure is %v, sent %v", a, got)
	}
	failing = false
	run()
	run()
	if len(got) != 2 || !strings.HasPrefix(got[1], "Bearer x ") || !strings.HasSuffix(got[1], "MCTS31") {
		t.Errorf("sent %v", got)
	}
	if o := w.do(200, "GET", births+"?query.District=South", ""); o.get("count") != 2.0 {
		t.Errorf("what was answered is not kept: %v", o)
	}
}

func TestASlowAddressDoesNotHoldUpTheOthers(t *testing.T) {
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1") // the addresses outside are this test
	most := maxRound
	maxRound = 100 * time.Millisecond
	defer func() { maxRound = most }()
	w := newWorld(t)
	got := []string{}
	outside := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path)
		if r.URL.Path == "/slow" {
			time.Sleep(60 * time.Millisecond)
			rw.WriteHeader(503)
		}
	}))
	defer outside.Close()
	for i := range 10 {
		w.birth(fmt.Sprint("B", i), "AA00000001", "")
	}
	for _, name := range []string{"slow", "quick"} {
		w.do(200, "PUT", "/v1/databases/births/automations/"+name, `{"enabled":true,"everySeconds":3600,"url":"`+outside.URL+"/"+name+`","map":{"x":"{ID}"}}`)
	}
	if err := w.g.automate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if at := slices.Index(got, "/quick"); at < 1 || at > 3 {
		t.Errorf("the other one began after %d answers", at)
	}
	// What was left is not kept until the next time, an hour later.
	if len(got) != 20 {
		t.Errorf("sent %d", len(got))
	}
	if o := w.do(200, "GET", "/v1/databases/births/automations", ""); o.get("automations", 0, "done") != 10.0 || o.get("automations", 1, "failed") != 10.0 {
		t.Errorf("the automations are %v", o)
	}
	if n := w.count(`SELECT count(*) FROM automations WHERE next_at < now() + interval '30 minutes'`); n != 0 {
		t.Errorf("%d are to run again now", n)
	}
}

func TestTheLogHasNoTokenOfAnAddress(t *testing.T) {
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1") // the address outside is this test
	w := newWorld(t)
	outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer outside.Close()
	w.birth("Bat", "AA00000001", "")
	w.do(200, "PUT", "/v1/databases/births/automations/send", `{"enabled":true,"everySeconds":10,"url":"`+strings.Replace(outside.URL, "//", "//made:up@", 1)+`/hooks/made-up?token=made-up","map":{"x":"{ID}"}}`)
	if err := w.g.automate(context.Background()); err != nil {
		t.Fatal(err)
	}
	if o := w.do(200, "GET", "/v1/databases/births/log?action=send", ""); o.str("log", 0, "detail", "to") != outside.URL {
		t.Errorf("the log says %v", o)
	}
}

func TestTheAutomationOfARevokedKeyStops(t *testing.T) {
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1") // the address outside is this test
	w := newWorld(t)
	ctx := context.Background()
	got := []string{}
	outside := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = append(got, r.URL.Path) }))
	defer outside.Close()
	c, key := w.Key(permManage, permData)
	other, reader := w.Key(permManage, permData)
	w.do(200, "PUT", "/v1/databases/births/grants/client:"+c.ID, `{"services":["*","manage"]}`)
	// One in a database of others, and one in its own that others use.
	w.as(key, nil, 201, "POST", "/v1/databases", `{"code":"theirs","name":"Theirs","schema":{"type":"object","properties":{"A":{"type":"string"}}}}`)
	w.as(key, nil, 200, "POST", "/v1/databases/theirs/publish", `{}`)
	w.as(key, nil, 200, "PUT", "/v1/databases/theirs/grants/client:"+other.ID, `{"services":["*","manage"]}`)
	automation := func(key, code, name, field string) {
		t.Helper()
		w.as(key, nil, 200, "PUT", "/v1/databases/"+code+"/automations/"+name, `{"enabled":true,"everySeconds":10,"url":"`+outside.URL+"/"+name+`","map":{"x":"{`+field+`}"}}`)
	}
	automation(key, "births", "gone", "Name")
	automation(w.key, "births", "stays", "Name")
	automation(key, "theirs", "gone-too", "A")
	automation(reader, "theirs", "stays-too", "A")
	if _, err := w.DB().Exec(ctx, `UPDATE block_clients SET revoked_at = now() WHERE id::text = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	w.as(key, nil, 401, "GET", "/v1/databases/theirs", "")
	w.birth("Bat", "AA00000001", "")
	w.as(reader, nil, 200, "POST", "/data/theirs/1.0/create", `{"write":{"content":{"A":"1"}}}`)
	if err := w.g.automate(ctx); err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"/stays", "/stays-too"}) {
		t.Errorf("sent to %v", got)
	}
	if o := w.do(200, "GET", "/v1/databases/births/automations", ""); !strings.Contains(o.str("automations", 0, "lastError"), "revoked") || o.str("automations", 1, "lastError") != "" {
		t.Errorf("the automations say %v", o)
	}
	// Whoever saves it again answers for it from then on.
	automation(reader, "theirs", "gone-too", "A")
	if err := w.g.automate(ctx); err != nil || !slices.Contains(got, "/gone-too") {
		t.Errorf("sent to %v: %v", got, err)
	}
}

func TestATextThatIsPutTogetherHasALimit(t *testing.T) {
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1") // the address outside is this test
	w := newWorld(t)
	sent := 0
	outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent++ }))
	defer outside.Close()
	many := strings.Repeat("{A}", 3000)
	w.do(201, "POST", "/v1/databases", `{"code":"long","name":"Long","schema":{"type":"object","properties":{"A":{"type":"string"},"B":{"type":"string","triggers":[
		{"conditions":[{"logic":"==","value":"many"}],"actions":[{"type":"set-value","value":"`+many+`"}]},
		{"conditions":[{"logic":"==","value":"two"}],"actions":[{"type":"set-value","value":"{A}-{A}"}]}]}}}}`)
	w.do(200, "POST", "/v1/databases/long/publish", `{}`)
	a := strings.Repeat("a", 100_000)
	// allocated is how many megabytes fn takes in all.
	allocated := func(fn func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		fn()
		runtime.ReadMemStats(&after)
		return (after.TotalAlloc - before.TotalAlloc) >> 20
	}
	if n := allocated(func() { w.do(400, "POST", "/data/long/1.0/create", `{"write":{"content":{"A":"`+a+`","B":"many"}}}`) }); n > 100 {
		t.Errorf("a trigger took %d MB", n)
	}
	if o := w.do(200, "POST", "/data/long/1.0/create", `{"write":{"content":{"A":"`+a[:49_000]+`","B":"two"}}}`); len(o.str("content", "B")) != 98_001 {
		t.Errorf("the trigger made %d characters", len(o.str("content", "B")))
	}
	w.do(400, "POST", "/data/long/1.0/create", `{"write":{"content":{"A":"`+a[:51_000]+`","B":"two"}}}`)

	w.do(200, "POST", "/data/long/1.0/create", `{"write":{"content":{"A":"`+a+`"}}}`)
	send := func(name, all string) object {
		t.Helper()
		w.do(200, "PUT", "/v1/databases/long/automations/"+name, `{"enabled":true,"everySeconds":10,"url":"`+outside.URL+`","when":{"field":"B","logic":"==","value":""},"map":{`+all+`}}`)
		if n := allocated(func() {
			if err := w.g.automate(context.Background()); err != nil {
				t.Fatal(err)
			}
		}); n > 200 {
			t.Errorf("the automation %s took %d MB", name, n)
		}
		o := w.do(200, "GET", "/v1/databases/long/automations", "")
		w.do(204, "DELETE", "/v1/databases/long/automations/"+name, "")
		return object(o.get("automations", 0).(map[string]any))
	}
	names := make([]string, 3000)
	for i := range names {
		names[i] = fmt.Sprintf(`"n%d":"{A}"`, i)
	}
	if one, all := send("one", `"x":"`+many+`"`), send("all", strings.Join(names, ",")); one.get("failed") != 1.0 || all.get("failed") != 1.0 || sent != 0 {
		t.Errorf("sent %d: %v, %v", sent, one, all)
	}
	if o := send("few", strings.Join(names[:20], ",")+`,"y":"{A} and {A}"`); o.get("done") != 1.0 || sent != 1 {
		t.Errorf("sent %d: %v", sent, o)
	}
}

func TestGovStacksDatabaseAPI(t *testing.T) {
	w := newWorld(t)
	o := w.do(200, "POST", "/database/modify", `{"group_name":"Test","catalog_name":"Mother and Child","code":"MCR","schema":{"type":"object","incrementIndex":30,"required":["ID"],"properties":{
		"ID":{"type":"string","primaryKey":true,"readOnly":true,"id":1,"triggers":[{"conditions":[{"logic":"==","value":"","gate":"&&"}],"actions":[{"type":"set-value","value":"MCTS{indexNoByCode}","field_id":1}]}]},
		"Child":{"type":"object","properties":{"ID":{"type":"string","id":13}}}}}}`)
	if o.get("properties", "Child", "properties", "ID", "id") != 13.0 {
		t.Errorf("the schema is %v", o)
	}
	o = w.do(200, "GET", "/databases", "")
	if o.len("databases") != 2 {
		t.Fatalf("the databases are %v", o)
	}
	id := w.count(`SELECT id FROM databases WHERE code = 'MCR'`)
	if o := w.do(200, "GET", fmt.Sprint("/database/", id), ""); o.str("code") != "MCR" || o.get("isDraft") != true || o.len("genericServices") != len(kinds) {
		t.Errorf("the database is %v", o)
	}
	other := w.client("")
	w.as(other, nil, 404, "GET", fmt.Sprint("/database/", id), "")
	w.as(other, nil, 404, "DELETE", fmt.Sprint("/database/", id), "")
	w.do(200, "DELETE", fmt.Sprint("/database/", id), "")
	w.do(200, "DELETE", fmt.Sprint("/database/", id), "") // asked again
	w.as(other, nil, 404, "DELETE", fmt.Sprint("/database/", id), "")
	w.do(404, "GET", fmt.Sprint("/database/", id), "")
	w.birth("Bat", "AA00000001", "")
	w.do(409, "DELETE", fmt.Sprint("/database/", w.count(`SELECT id FROM databases WHERE code = 'births'`)), "")
}

func TestStatisticsDocumentAndRetention(t *testing.T) {
	w := newWorld(t)
	w.birth("Bat", "AA00000001", `,"District":"North","Born":"2026-01-05"`)
	id := w.birth("Bold", "AA00000001", `,"District":"North","Born":"2026-02-05"`)
	o := w.do(200, "GET", "/v1/databases/births/statistics?groupBy=District&days=7", "")
	if o.get("records") != 2.0 || o.str("groups", 0, "value") != "North" || o.get("groups", 0, "count") != 2.0 || o.len("days") != 7 || o.get("days", 6, "actions", "create") != 2.0 {
		t.Errorf("the statistics are %v", o)
	}
	if o := w.do(200, "GET", "/v1/databases/births/statistics?groupBy=Born&period=month", ""); o.len("groups") != 2 || o.str("groups", 0, "value") != "2026-01" {
		t.Errorf("by month: %v", o.get("groups"))
	}
	w.do(400, "GET", "/v1/databases/births/statistics?groupBy=Name", "")

	o = w.do(200, "GET", births+"/openapi.json", "")
	made := object(o.get("paths", births+"/create", "post").(map[string]any))
	if made.str("requestBody", "content", "application/json", "schema", "properties", "write", "properties", "content", "properties", "ID", "description") != "Registration number" {
		t.Errorf("the document says %v", made)
	}

	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","retentionDays":30}`)
	w.do(204, "POST", births+"/"+id+"/archive", "")
	if o := w.do(200, "GET", births, ""); o.get("count") != 1.0 {
		t.Errorf("an archived record is in the list: %v", o)
	}
	if o := w.do(200, "GET", births+"?archived=true", ""); o.get("count") != 1.0 {
		t.Errorf("the archive has %v", o)
	}
	if err := w.g.clean(context.Background()); err != nil || w.count(`SELECT count(*) FROM records`) != 2 {
		t.Errorf("it is gone too soon: %v", err)
	}
	if _, err := w.DB().Exec(context.Background(), `UPDATE records SET archived_at = now() - interval '31 days' WHERE archived_at IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if err := w.g.clean(context.Background()); err != nil || w.count(`SELECT count(*) FROM records`) != 1 {
		t.Errorf("it is not gone: %v", err)
	}
	w.do(200, "POST", "/v1/databases/births/archive", `{"archived":true}`)
	w.do(409, "POST", births+"/create", `{"write":{"content":{"Name":"Late","Mother":"AA00000001"}}}`)
	w.do(200, "GET", births, "")
}

func TestAValueThatLooksLikeASecret(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	schema := func(more string) string {
		return `{"type":"object","properties":{"No":{"type":"string","primaryKey":true},"Answers":{"type":"object","format":"json"},"Lines":{"type":"array","items":{"type":"object","properties":{"Any":{"type":"object","format":"json"}}}}` + more + `}}`
	}
	w.do(201, "POST", "/v1/databases", `{"code":"forms","name":"Forms","schema":`+schema("")+`}`)
	w.do(200, "POST", "/v1/databases/forms/publish", `{}`)
	const at = "/data/forms/1.0"
	w.do(400, "POST", at+"/create", `{"write":{"content":{"No":"1","Answers":{"$sealed":"x"}}}}`)
	w.do(400, "POST", at+"/create", `{"write":{"content":{"No":"1","Lines":[{"Any":{"$sealed":"x"}}]}}}`)
	w.do(200, "POST", at+"/create", `{"write":{"content":{"No":"0","Answers":{"$sealed":"x","other":1}}}}`)

	// Records that were written with one before are still used, and deleted.
	ids := []string{}
	for _, no := range []string{"1", "2", "3"} {
		ids = append(ids, w.do(200, "POST", at+"/create", `{"write":{"content":{"No":"`+no+`","Answers":{"a":1},"Lines":[{"Any":{"a":1}}]}}}`).str("content", keyRecord))
	}
	if _, err := w.DB().Exec(ctx, `UPDATE records SET data = replace(data::text, '{"a": 1}', '{"$sealed": "x"}')::jsonb`); err != nil {
		t.Fatal(err)
	}
	w.do(200, "PUT", at+"/update", `{"query":{"content":{"No":"1"}},"write":{"content":{"Answers":{"b":2}}}}`)
	w.do(200, "PUT", "/v1/databases/forms/key", `{}`)
	w.do(200, "PUT", "/v1/databases/forms/key", `{}`)
	w.do(200, "PUT", "/v1/databases/forms/schema", schema(`,"New":{"type":"string"}`))
	w.do(200, "POST", "/v1/databases/forms/publish", `{}`)
	if o := w.do(200, "POST", at+"/read", `{"query":{"content":{"No":"2"}}}`); o.str("content", "Answers", keySealed) != "x" {
		t.Errorf("the record is now %v", o)
	}
	w.do(204, "DELETE", at+"/2/delete", "")
	w.do(204, "POST", "/v1/databases/forms/records/"+ids[2]+"/erase", "")
}

func TestOneBrokenRecordDoesNotStopRetention(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.do(200, "PUT", "/v1/databases/births", `{"name":"Births","retentionDays":1}`)
	broken := w.birth("Bat", "AA00000001", `,"Diagnosis":"flu"`)
	w.birth("Bold", "AA00000002", "")
	w.birth("Dorj", "AA00000003", "")
	if _, err := w.DB().Exec(ctx, `UPDATE records SET archived_at = now() - interval '9 days', data = regexp_replace(data::text, '"\$sealed": "[^"]*"', '"$sealed": "x"')::jsonb`); err != nil {
		t.Fatal(err)
	}
	if err := w.g.clean(ctx); err == nil {
		t.Error("nobody is told of the record that cannot be erased")
	}
	if n := w.count(`SELECT count(*) FROM records`); n != 1 || w.count(`SELECT count(*) FROM records WHERE id = $1`, broken) != 1 {
		t.Errorf("%d records are left", n)
	}
}

func TestTwoWritersOfOneValue(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/v1/databases", `{"code":"plates","name":"Plates","schema":{"type":"object","properties":{"Plate":{"type":"string","primaryKey":true}}}}`)
	w.do(200, "POST", "/v1/databases/plates/publish", `{}`)
	var wait sync.WaitGroup
	codes := make(chan int, 8)
	for range 8 {
		wait.Go(func() {
			req := httptest.NewRequest("POST", "/data/plates/1.0/create", strings.NewReader(`{"write":{"content":{"Plate":"0001"}}}`))
			req.Header.Set("Authorization", "Bearer "+w.key)
			rec := httptest.NewRecorder()
			w.Router.ServeHTTP(rec, req)
			codes <- rec.Code
		})
	}
	wait.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	if got[200] != 1 || got[409] != 7 {
		t.Errorf("eight writers of one plate were answered %v", got)
	}
}

func TestAnOlderVersionsTriggerDoesNotTellASecret(t *testing.T) {
	w := newWorld(t)
	schema := func(secret, triggers string) string {
		return `{"type":"object","properties":{"No":{"type":"string"},"Pin":{"type":"string"` + secret + `},"Copy":{"type":"string"` + secret + `` + triggers + `},"Out":{"type":"string"` + triggers + `},
			"Is":{"type":"string"` + strings.Replace(triggers, `{"actions":[{"type":"set-value","value":"{No}/{Pin}"}]}`, `{"conditions":[{"field":"Pin","logic":"==","value":"1234"}],"actions":[{"type":"set-value","value":"yes"}]}`, 1) + `}}}`
	}
	w.do(201, "POST", "/v1/databases", `{"code":"pins","name":"Pins","schema":`+schema("", `,"triggers":[{"actions":[{"type":"set-value","value":"{No}/{Pin}"}]}]`)+`}`)
	key := w.do(200, "PUT", "/v1/databases/pins/key", `{}`).str("key")
	w.do(200, "POST", "/v1/databases/pins/publish", `{}`)
	const content = `{"write":{"content":{"No":"1","Pin":"1234"}}}`
	if o := w.do(200, "POST", "/data/pins/1.0/create", content); o.str("content", "Out") != "1/1234" || o.str("content", "Is") != "yes" {
		t.Errorf("before: %v", o)
	}
	w.do(200, "PUT", "/v1/databases/pins/schema", schema(`,"secret":true`, ""))
	w.do(200, "POST", "/v1/databases/pins/publish", `{"acceptBreaking":true}`)
	id := w.do(200, "POST", "/data/pins/1.0/create", content).str("content", keyRecord)
	o := w.read(w.as(w.key, headers{headerKey: key}, 200, "POST", "/data/pins/2.0/read", `{"query":{"content":{"`+keyRecord+`":"`+id+`"}}}`))
	if o.str("content", "Out") != "1/" || o.get("content", "Is") != nil || o.str("content", "Pin") != "1234" {
		t.Errorf("after: %v", o)
	}
	if o.str("content", "Copy") != "1/1234" { // it is a secret itself
		t.Errorf("a secret made of a secret: %v", o)
	}
}
