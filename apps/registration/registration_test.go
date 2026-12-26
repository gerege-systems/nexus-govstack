package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blocktest"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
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

type world struct {
	blocktest.Block
	t   *testing.T
	g   *registration
	key string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1")
	t.Setenv("ENVIRONMENT", "test")
	w := &world{t: t}
	w.Block = blocktest.New(t, options(), func(b *blocksdk.Block) { w.g = setup(b) })
	_, w.key = w.Key(permDesign, permApply, permProcess, permManage, permPeople, permStatistics)
	return w
}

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

type headers map[string]string

func (w *world) as(key string, more headers, status int, method, path, body string) *httptest.ResponseRecorder {
	w.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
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
	text := rec.Body.String()
	if strings.HasPrefix(text, "[") {
		text = `{"all":` + text + `}`
	}
	var o object
	if strings.HasPrefix(text, "{") {
		if err := json.Unmarshal([]byte(text), &o); err != nil {
			w.t.Fatal(err)
		}
	}
	return o
}

func (w *world) do(status int, method, path, body string) object {
	w.t.Helper()
	return w.read(w.as(w.key, nil, status, method, path, body))
}

// person does something as an operator or an applicant.
func (w *world) person(name string, status int, method, path, body string) object {
	w.t.Helper()
	return w.read(w.as(w.key, headers{headerPerson: name}, status, method, path, body))
}

func (w *world) work() {
	w.t.Helper()
	if err := w.g.work(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.DB().Exec(context.Background(), sql, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) count(sql string, args ...any) (n int) {
	w.t.Helper()
	if err := w.DB().QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// neighbour is another system, which answers as answer says.
func (w *world) neighbour(name string, answer func(n int, r *http.Request, body string) (int, string)) *atomic.Int32 {
	w.t.Helper()
	n := &atomic.Int32{}
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		code, text := answer(int(n.Add(1)), r, string(body))
		rw.WriteHeader(code)
		_, _ = rw.Write([]byte(text))
	}))
	w.t.Cleanup(s.Close)
	w.do(200, "PUT", "/v1/connections/"+name, fmt.Sprintf(`{"url":%q,"headers":{"Authorization":"Bearer secret-key"}}`, s.URL))
	return n
}

func TestTheOpenAPIDocumentIsTheRoutes(t *testing.T) {
	if err := newWorld(t).CheckOpenAPI(); err != nil {
		t.Error(err)
	}
}

// example is the service that the designer offers to begin with. change edits it.
func example(t *testing.T, change func(*Service)) *Service {
	t.Helper()
	raw, err := os.ReadFile("web/example.json")
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(s); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(s)
	}
	return s
}

func (w *world) publish(change func(*Service)) *Service {
	w.t.Helper()
	s := example(w.t, change)
	if w.count(`SELECT count(*) FROM services WHERE key = $1`, s.Key) == 0 {
		w.do(201, "POST", "/v1/services", string(encode(s)))
	} else {
		w.do(200, "PUT", "/v1/services/"+s.Key, string(encode(s)))
	}
	w.do(200, "POST", "/v1/services/"+s.Key+"/publish", "")
	return s
}

// payFirst has no desk that takes money, so that it is paid before sending.
func payFirst(s *Service) { s.Roles[0].Cash = false }

// people are an operator at each desk of the example.
func (w *world) people() {
	w.t.Helper()
	for name, group := range map[string]string{"front@example.mn": "front-desk", "inspector@example.mn": "inspectors", "registrar@example.mn": "registrars", "registrar2@example.mn": "registrars"} {
		u := w.do(201, "POST", "/scim/v2/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"`+name+`","displayName":"Op `+name+`","active":true}`)
		if found := w.do(200, "GET", `/scim/v2/Groups?filter=displayName%20eq%20%22`+group+`%22`, ""); found.len("Resources") > 0 {
			w.do(200, "PATCH", "/scim/v2/Groups/"+found.str("Resources", 0, "id"), `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"add","path":"members","value":[{"value":"`+u.str("id")+`"}]}]}`)
			continue
		}
		w.do(201, "POST", "/scim/v2/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"`+group+`","members":[{"value":"`+u.str("id")+`"}]}`)
	}
}

const pdf = "%PDF-1.4\n%fake\n"

func upload(document, name, body string) string {
	return fmt.Sprintf(`{"document":%q,"name":%q,"type":"application/pdf","content":%q}`, document, name, base64.StdEncoding.EncodeToString([]byte(body)))
}

const answered = `{"values":{"activity":"food","turnover":60000000,"company_name":"Тэнгэр ХХК","email":"a@example.mn","phone":"9911-2233","owners":[{"name":"А","share":60},{"name":"Б","share":40}],"area":100,"staff":2}}`

// draft is an application of the example with everything but the payment.
func (w *world) draft(who string) string {
	w.t.Helper()
	id := w.person(who, 201, "POST", "/v1/my/applications", `{"service":"business"}`).str("application", "id")
	w.person(who, 200, "PATCH", "/v1/my/applications/"+id, answered)
	for _, d := range []string{"charter", "lease"} {
		w.person(who, 201, "POST", "/v1/my/applications/"+id+"/documents", upload(d, d+".pdf", pdf))
	}
	return id
}

// paid notes that everything due was paid.
func (w *world) paid(id string) {
	w.t.Helper()
	w.exec(`INSERT INTO payments (application_id, fees, currency, amount, method, state, created_by, paid_at) VALUES ($1, '[{"fee":"company_fee","registration":"company","amount":44000},{"fee":"food_fee","registration":"food","amount":70000}]', 'MNT', 114000, 'online', 'paid', 'test', now())`, id)
}

func (w *world) task(role string) string {
	w.t.Helper()
	var id string
	if err := w.DB().QueryRow(context.Background(), `SELECT id FROM tasks WHERE role = $1 AND state = 'open' ORDER BY created_at DESC LIMIT 1`, role).Scan(&id); err != nil {
		w.t.Fatalf("no task of %s: %v", role, err)
	}
	return id
}

func (w *world) state(who, id string) string {
	w.t.Helper()
	return w.person(who, 200, "GET", "/v1/my/applications/"+id, "").str("application", "state")
}

func TestTheExampleHasNoFaults(t *testing.T) {
	if all := example(t, nil).check(); len(all) > 0 {
		t.Fatal(all)
	}
}

func TestFromTheFormToTheCertificate(t *testing.T) {
	w := newWorld(t)
	t.Setenv(envAddress, "https://register.example.mn")
	w.publish(func(s *Service) {
		payFirst(s)
		each(s.screenElements(), func(e *Element) {
			if e.ID == "email" {
				e.Claim, e.Default = "email", ""
			}
		})
	})
	w.people()
	const who = "citizen-1"

	id := w.person(who, 201, "POST", "/v1/my/applications", `{"service":"business","claims":{"name":"Бат","email":"bat@example.mn"}}`).str("application", "id")
	mine := "/v1/my/applications/" + id
	o := w.person(who, 200, "PATCH", mine, `{"values":{"activity":"food","turnover":60000000}}`)
	if o.len("state", "registrations") != 3 || o.get("state", "values", "email") != "bat@example.mn" {
		t.Fatalf("a large food shop has three registrations, and its e-mail comes from the sign-in: %v", o)
	}
	if o = w.person(who, 200, "PATCH", mine, `{"values":{"activity":"other","turnover":1}}`); o.len("state", "registrations") != 2 {
		t.Fatalf("a small office may choose VAT and has no food permit: %v", o.get("state", "registrations"))
	}
	w.person(who, 422, "POST", mine+"/send", `{"confirmed":true}`)
	w.person(who, 400, "PATCH", mine, answered) // the e-mail is not theirs to change here
	o = w.person(who, 200, "PATCH", mine, strings.Replace(answered, `"email":"a@example.mn",`, "", 1))
	if o.get("due", "amount") != 114000.0 {
		t.Fatalf("44000 + 20000 + 100 × 500 is due: %v", o.get("due"))
	}
	for _, d := range []string{"charter", "lease"} {
		w.person(who, 201, "POST", mine+"/documents", upload(d, d+".pdf", pdf))
	}
	o = w.person(who, 422, "POST", mine+"/send", `{"confirmed":true}`)
	if o.len("details") == 0 {
		t.Fatalf("it is not paid: %v", o)
	}
	w.paid(id)
	w.person(who, 400, "POST", mine+"/send", `{"confirmed":false}`)
	o = w.person(who, 200, "POST", mine+"/send", `{"confirmed":true}`)
	if o.str("application", "state") != statePending || o.str("application", "number") == "" || o.get("application", "dueAt") == nil {
		t.Fatalf("it was sent: %v", o.get("application"))
	}
	w.person(who, 409, "PATCH", mine, `{"values":{"area":5}}`)

	// The front desk sends it back.
	front := "/v1/work/tasks/" + w.task("front")
	w.person("inspector@example.mn", 404, "GET", front, "")
	w.person("front@example.mn", 400, "POST", front+"/decision", `{"decision":"sentBack"}`)
	w.person("front@example.mn", 200, "POST", front+"/decision", `{"decision":"sentBack","note":"Нэр буруу","marks":[{"field":"company_name","note":"ХХК гэж бич"},{"document":"lease","note":"Бүдэг"}]}`)
	o = w.person(who, 200, "GET", mine, "")
	if o.str("application", "state") != stateSentBack || o.len("marks") != 2 {
		t.Fatalf("it came back with marks: %v", o)
	}
	if o = w.person(who, 422, "POST", mine+"/send", `{"confirmed":true}`); o.len("details") == 0 {
		t.Fatalf("a document that was marked has to be given again: %v", o)
	}
	w.person(who, 201, "POST", mine+"/documents", upload("lease", "lease2.pdf", pdf))
	w.person(who, 200, "PATCH", mine, `{"values":{"company_name":"Тэнгэрлэг ХХК"}}`)
	w.person(who, 200, "POST", mine+"/send", `{"confirmed":true}`)

	// Now it goes on, to two desks at once.
	front = "/v1/work/tasks/" + w.task("front")
	o = w.person("front@example.mn", 200, "PATCH", front, `{"values":{"phone":"8811-2233"}}`)
	if o.get("changed", "phone", "from") != "9911-2233" {
		t.Fatalf("a correction is remembered: %v", o.get("changed"))
	}
	w.person("front@example.mn", 200, "POST", front+"/decision", `{"decision":"approved"}`)
	inspector, registrar := "/v1/work/tasks/"+w.task("inspector"), "/v1/work/tasks/"+w.task("registrar")

	o = w.person("registrar@example.mn", 200, "GET", registrar, "")
	if o.get("values", "area") != nil || o.get("values", "company_name") != "Тэнгэрлэг ХХК" {
		t.Fatalf("the registrar sees what is about the company only: %v", o.get("values"))
	}
	if o.len("documents") != 1 {
		t.Fatalf("and the charter only: %v", o.get("documents"))
	}
	w.person("registrar@example.mn", 409, "POST", registrar+"/decision", `{"decision":"approved"}`)
	w.person("registrar@example.mn", 200, "POST", registrar+"/claim", "")
	w.person("registrar2@example.mn", 409, "POST", registrar+"/claim", "")
	w.person("registrar@example.mn", 200, "POST", registrar+"/decision", `{"decision":"approved"}`)
	if got := w.state(who, id); got != statePending {
		t.Fatalf("the inspector is not done and it is %s", got)
	}
	o = w.person(who, 200, "GET", mine, "")
	if o.len("documents") != 3 {
		t.Fatalf("the certificate is there before the permit: %v", o.get("documents"))
	}

	o = w.person("inspector@example.mn", 422, "POST", inspector+"/decision", `{"decision":"approved"}`)
	if o.len("details") != 4 {
		t.Fatalf("two fields, the original and the permit are missing: %v", o)
	}
	w.person("inspector@example.mn", 422, "POST", inspector+"/decision", `{"decision":"approved","values":{"inspected_on":"2199-01-01","clean":true}}`)
	w.person("inspector@example.mn", 200, "POST", inspector+"/originals/health", `{"seen":true}`)
	w.person("inspector@example.mn", 201, "POST", inspector+"/messages", `{"text":"Маргааш очно"}`)
	w.person("inspector@example.mn", 200, "POST", inspector+"/documents", upload("food_permit", "permit.pdf", pdf+"signed"))
	w.person("inspector@example.mn", 200, "POST", inspector+"/decision", `{"decision":"approved","values":{"inspected_on":"2026-01-05","clean":true}}`)

	o = w.person(who, 200, "GET", mine, "")
	if o.str("application", "state") != stateApproved || o.len("documents") != 4 || o.len("messages") != 1 {
		t.Fatalf("it is approved, with two results: %v", o)
	}
	for _, d := range o["documents"].([]any) {
		d := object(d.(map[string]any))
		if d.get("result") != true {
			continue
		}
		rec := w.as(w.key, headers{headerPerson: who}, 200, "GET", mine+"/documents/"+d.str("id"), "")
		if !strings.HasPrefix(rec.Body.String(), "%PDF") {
			t.Fatal("it is no PDF")
		}
		w.as(w.key, headers{headerPerson: "citizen-2"}, 404, "GET", mine+"/documents/"+d.str("id"), "")
		c := w.read(w.as("", nil, 200, "GET", "/v1/verify/"+strings.ToLower(d.str("code")), ""))
		if c.str("state") != "valid" || strings.Contains(fmt.Sprint(c), "Тэнгэр") {
			t.Fatalf("anybody can check it, and learns nobody's name: %v", c)
		}
		if d.str("document") == "company_certificate" {
			w.do(200, "POST", "/v1/applications/"+id+"/results/"+d.str("id")+"/revoke", "")
			if c := w.read(w.as("", nil, 200, "GET", "/v1/verify/"+d.str("code"), "")); c.str("state") != "revoked" {
				t.Fatalf("it was taken back: %v", c)
			}
		}
	}
	w.as("", nil, 404, "GET", "/v1/verify/AAAA-AAAA-AAAA-AAAA", "")

	o = w.do(200, "GET", "/v1/statistics", "")
	if o.get("services", 0, "approved") != 1.0 || o.get("services", 0, "sentBack") != 1.0 || o.len("fees") != 2 {
		t.Fatalf("the figures: %v", o)
	}
	o = w.do(200, "GET", "/v1/applications/"+id, "")
	if strings.Contains(fmt.Sprint(o), "Тэнгэр") || o.len("log") < 10 {
		t.Fatalf("those in charge see where it was, and no answers: %v", o)
	}
}

func TestThePortalHasAName(t *testing.T) {
	open := func(name string) string {
		t.Setenv(envName, name)
		files, _ := fs.Sub(portal, "portal")
		rec := httptest.NewRecorder()
		portalPage(files, "portal.html")(rec, httptest.NewRequest("GET", "/portal", nil))
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatal(rec.Code, rec.Header())
		}
		return rec.Body.String()
	}
	if strings.Contains(open(""), "data-name") {
		t.Fatal("it has no name of its own")
	}
	if !strings.Contains(open(`Хурдан "1" <Платформ>`), `<html data-name="Хурдан &#34;1&#34; &lt;Платформ&gt;" lang="mn">`) {
		t.Fatal("the page is told the name")
	}
}
