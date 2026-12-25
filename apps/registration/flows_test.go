package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/jackc/pgx/v5"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

// simple is a service with one form, one fee when there is one, and the roles
// that a test is about.
func simple(roles ...*Role) func(*Service) {
	return func(s *Service) {
		*s = Service{Key: "simple", Name: Text{"mn": "Энгийн"}, Languages: []string{"mn"},
			Registrations: []*Registration{{ID: "only", Name: Text{"": "Only"}, Mandatory: "all"}},
			Screens: []*Screen{{ID: "form", Kind: screenForm, Name: Text{"": "Form"}, Elements: []*Element{
				{ID: "number_of", Type: typeNumber, Label: Text{"": "Number"}}, {ID: "found", Type: "text", Label: Text{"": "Found"}, ReadOnly: true}}}},
			Roles: roles}
		for _, r := range roles {
			if r.ID != "" && len(s.Start) == 0 {
				s.Start = []string{r.ID}
			}
		}
	}
}

func human(id string, to ...string) *Role {
	return &Role{ID: id, Name: Text{"": id}, Groups: []string{"front-desk"}, Approved: &Outcome{To: to}, Rejected: &Outcome{To: []string{theEnd}}, SentBack: &Outcome{}}
}

func (w *world) apply(who, values string) string {
	w.t.Helper()
	id := w.person(who, 201, "POST", "/v1/my/applications", `{"service":"simple"}`).str("application", "id")
	w.person(who, 200, "PATCH", "/v1/my/applications/"+id, `{"values":`+values+`}`)
	w.person(who, 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	return id
}

func (w *world) approve(role string) {
	w.t.Helper()
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task(role)+"/decision", `{"decision":"approved"}`)
}

func (w *world) open() string {
	w.t.Helper()
	var all string
	if err := w.DB().QueryRow(context.Background(), `SELECT coalesce(string_agg(role, ' ' ORDER BY role), '') FROM tasks WHERE state = 'open'`).Scan(&all); err != nil {
		w.t.Fatal(err)
	}
	return all
}

func TestRolesAtOnceAndOneThatWaits(t *testing.T) {
	w := newWorld(t)
	w.people()
	last := human("last", theEnd)
	last.WaitForOthers = true
	skipped := human("skipped", "last")
	skipped.When = &Condition{Field: "number_of", Op: ">", Value: 100}
	w.publish(simple(human("first", "left", "right", "skipped"), human("left", "last"), human("right", "last"), skipped, last))
	id := w.apply("a", `{"number_of":5}`)
	for _, step := range []struct{ role, open string }{{"first", "left right"}, {"left", "right"}, {"right", "last"}, {"last", ""}} {
		w.approve(step.role)
		if got := w.open(); got != step.open {
			t.Fatalf("after %s it is at %q, want %q", step.role, got, step.open)
		}
	}
	if w.count(`SELECT count(*) FROM applications WHERE id = $1 AND state = 'approved' AND ended_at IS NOT NULL`, id) != 1 {
		t.Fatal("it is not approved")
	}
}

func TestSentBackEverybodyBeginsAgain(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(simple(human("first", "left", "right"), human("left", theEnd), human("right", theEnd)))
	id := w.apply("a", `{"number_of":5}`)
	w.approve("first")
	w.approve("left")
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("right")+"/decision", `{"decision":"sentBack","note":"?"}`)
	if got := w.open(); got != "" {
		t.Fatalf("while it is with its applicant nobody has it: %s", got)
	}
	w.person("a", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	if got := w.open(); got != "right" {
		t.Fatalf("it comes back to who sent it back: %s", got)
	}
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("right")+"/decision", `{"decision":"rejected","note":"no"}`)
	if got := w.state("a", id); got != stateRejected {
		t.Fatal(got)
	}
}

func TestTwoDecisionsAtOnce(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(simple(human("first", "left", "right"), human("left", "last"), human("right", "last"), human("last", theEnd)))
	w.apply("a", `{}`)
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("first")+"/decision", `{"decision":"approved"}`)
	var all sync.WaitGroup
	codes := make(chan int, 16)
	for _, task := range []string{w.task("left"), w.task("right")} {
		for range 4 {
			all.Go(func() {
				req := httptest.NewRequest("POST", "/v1/work/tasks/"+task+"/decision", strings.NewReader(`{"decision":"approved"}`))
				req.Header.Set("Authorization", "Bearer "+w.key)
				req.Header.Set(headerPerson, "front@example.mn")
				rec := httptest.NewRecorder()
				w.Router.ServeHTTP(rec, req)
				codes <- rec.Code
			})
		}
	}
	all.Wait()
	close(codes)
	count := map[int]int{}
	for c := range codes {
		count[c]++
	}
	if count[200] != 2 || count[409] != 6 || w.count(`SELECT count(*) FROM tasks WHERE role = 'last'`) != 1 {
		t.Fatalf("each is decided once, and the last has it once: %v", count)
	}
}

func TestABotAsksAnotherSystem(t *testing.T) {
	w := newWorld(t)
	w.people()
	var saw []string
	var mu sync.Mutex
	calls := w.neighbour("registry", func(n int, r *http.Request, body string) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		saw = append(saw, r.Method+" "+r.URL.String()+" "+body)
		switch n {
		case 1:
			return 503, ``
		case 3:
			return 404, `{}`
		case 4:
			return 400, `{"error":"bad"}`
		}
		return 200, `{"owner":{"name":"Дорж"},"ok":true}`
	})
	bot := &Role{ID: "look", Name: Text{"": "Look"}, Kind: "bot", Action: "ask", Approved: &Outcome{To: []string{"desk"}}, Rejected: &Outcome{To: []string{theEnd}}}
	w.publish(func(s *Service) {
		simple(bot, human("desk", theEnd))(s)
		s.Actions = []*Action{{ID: "ask", Name: Text{"": "Ask"}, Steps: []*Step{
			{Do: doCall, Connection: "registry", Method: "POST", Path: "/things/{number_of}", Query: []Pair{{"q", `"a&b"`}}, Send: []Pair{{"what.number", "number_of"}, {"by", "application.number"}}, OK: "answer.ok", Save: []Pair{{"found", "answer.owner.name"}}}}}}
	})
	id := w.apply("a", `{"number_of":7}`)
	w.work()
	if calls.Load() != 1 || w.open() != "look" {
		t.Fatalf("after one try that failed it waits: %d %s", calls.Load(), w.open())
	}
	w.exec(`UPDATE tasks SET next_at = now()`)
	w.work()
	mu.Lock()
	if want := fmt.Sprintf(`POST /things/7?q=a%%26b {"by":"%d-000001","what":{"number":7}}`, time.Now().Year()); saw[1] != want {
		t.Errorf("sent %s, want %s", saw[1], want)
	}
	mu.Unlock()
	o := w.person("front@example.mn", 200, "GET", "/v1/work/tasks/"+w.task("desk"), "")
	if o.get("values", "found") != "Дорж" {
		t.Fatalf("what it found is there: %v", o.get("values"))
	}
	w.person("a", 200, "GET", "/v1/my/applications/"+id, "")

	// "No" is an answer, and a mistake waits for somebody.
	second := w.apply("b", `{"number_of":8}`)
	w.work()
	if got := w.state("b", second); got != stateRejected {
		t.Fatalf("a 404 rejects it: %s", got)
	}
	third := w.apply("c", `{"number_of":9}`)
	w.work()
	if o := w.do(200, "GET", "/v1/overview", ""); o.get("stuck") != 1.0 {
		t.Fatalf("one is stuck: %v", o)
	}
	if o := w.do(200, "GET", "/v1/applications?state=stuck", ""); o.len("applications") != 1 {
		t.Fatalf("and can be found: %v", o)
	}
	task := w.do(200, "GET", "/v1/applications/"+third, "").str("tasks", 0, "id")
	w.do(202, "POST", "/v1/tasks/"+task+"/retry", "")
	w.work()
	if got := w.state("c", third); got != statePending || w.count(`SELECT count(*) FROM tasks WHERE role = 'desk' AND state = 'open'`) != 2 {
		t.Fatalf("then it goes on: %s", got)
	}
}

func TestPayingOnline(t *testing.T) {
	w := newWorld(t)
	t.Setenv(envAddress, "https://register.example.mn")
	paid := false
	var asked string
	calls := w.neighbour("bank", func(_ int, r *http.Request, body string) (int, string) {
		if r.Method == "POST" {
			asked = body
			return 200, `{"invoice":{"id":"INV-1","link":"https://pay.example.mn/INV-1"}}`
		}
		return 200, fmt.Sprintf(`{"state":%q}`, map[bool]string{true: "PAID", false: "NEW"}[paid])
	})
	w.do(400, "PUT", "/v1/settings", `{"logDays":365,"draftDays":90,"payment":{"connection":"bank","path":"/invoices","send":[{"name":"sum","value":"nothing"}],"url":"answer.invoice.link","reference":"answer.invoice.id","checkPath":"/invoices/{payment.reference}","paid":"answer.state = \"PAID\""}}`)
	w.do(200, "PUT", "/v1/settings", `{"logDays":365,"draftDays":90,"payment":{"connection":"bank","path":"/invoices","send":[{"name":"sum","value":"payment.amount"},{"name":"text","value":"payment.description"},{"name":"tell","value":"payment.notifyUrl"}],
		"url":"answer.invoice.link","reference":"answer.invoice.id","checkPath":"/invoices/{payment.reference}","paid":"answer.state = \"PAID\""}}`)
	w.publish(payFirst)
	id := w.draft("a")
	mine := "/v1/my/applications/" + id
	p := w.person("a", 201, "POST", mine+"/payments", `{"returnUrl":"https://portal.example.mn/"}`)
	if p.str("url") != "https://pay.example.mn/INV-1" || p.get("amount") != 114000.0 || !strings.Contains(asked, `"sum":114000`) || !strings.Contains(asked, "https://register.example.mn/v1/payments/"+p.str("id")+"/changed") {
		t.Fatalf("%v %s", p, asked)
	}
	if again := w.person("a", 201, "POST", mine+"/payments", `{}`); again.str("id") != p.str("id") || calls.Load() != 1 {
		t.Fatal("the same invoice is used again")
	}
	w.person("a", 422, "POST", mine+"/send", `{"confirmed":true}`)
	// Whoever says that it was paid is not believed.
	w.as("", nil, 204, "POST", "/v1/payments/"+p.str("id")+"/changed", `{"state":"PAID"}`)
	if err := w.g.checkPayments(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.person("a", 422, "POST", mine+"/send", `{"confirmed":true}`)
	paid = true
	if o := w.person("a", 200, "POST", mine+"/payments/check", ""); o.str("payments", 0, "state") != "paid" || o.get("due", "amount") != 0.0 {
		t.Fatalf("now it is: %v", o)
	}
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	w.person("a", 409, "POST", mine+"/payments", `{}`)
}

func TestAFeeBeforeARoleAndOneAtTheEnd(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		desk := human("desk", "office")
		desk.Cash = true
		simple(desk, human("office", theEnd))(s)
		s.Registrations[0].Fees = []*Fee{{ID: "middle", Name: Text{"": "Middle"}, Currency: "MNT", Amount: 10, Before: "office"}, {ID: "last", Name: Text{"": "Last"}, Currency: "MNT", Amount: 5, Before: theEnd}}
		s.Documents = []*Document{{ID: "paper", Name: Text{"": "Paper"}}}
		s.Templates = []*Template{{ID: "t", Name: Text{"": "T"}, Items: []*Item{{Type: "text", Text: Text{"": "{certificate.number}"}}, {Type: "qr", Text: Text{"": "{certificate.code}"}}}}}
		s.Registrations[0].Results = []*Result{{Document: "paper", Template: "t"}}
	})
	id := w.apply("a", `{}`)
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("desk")+"/decision", `{"decision":"approved"}`)
	if got := w.state("a", id); got != statePayment || w.open() != "" {
		t.Fatalf("the office waits for the money: %s %s", got, w.open())
	}
	settle := func(fee string, amount int) {
		w.exec(`INSERT INTO payments (application_id, fees, currency, amount, method, state, created_by, paid_at) VALUES ($1, $2, 'MNT', $3, 'cash', 'paid', 'test', now())`, id, fmt.Sprintf(`[{"fee":%q,"registration":"only","amount":%d}]`, fee, amount), amount)
		if err := w.g.InTx(context.Background(), func(tx pgx.Tx) error {
			a, err := w.g.application(context.Background(), tx, id, forUpdate)
			if err != nil {
				return err
			}
			return w.g.paidUp(context.Background(), tx, a, itself)
		}); err != nil {
			t.Fatal(err)
		}
	}
	settle("middle", 10)
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("office")+"/decision", `{"decision":"approved"}`)
	if got := w.state("a", id); got != statePayment {
		t.Fatalf("and the applicant for the last of it: %s", got)
	}
	if o := w.person("a", 200, "GET", "/v1/my/applications/"+id, ""); o.get("due", "amount") != 5.0 {
		t.Fatalf("%v", o.get("due"))
	}
	settle("last", 5)
	if got := w.state("a", id); got != stateApproved {
		t.Fatal(got)
	}
}

func TestAFeeCanWaitForTheDeskThatTakesCash(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		desk := human("desk", theEnd)
		desk.Cash = true
		simple(desk)(s)
		s.Registrations[0].Fees = []*Fee{{ID: "fee", Name: Text{"": "Fee"}, Currency: "MNT", Amount: 10}}
	})
	id := w.apply("a", `{"number_of":3}`)
	task := "/v1/work/tasks/" + w.task("desk")
	if o := w.person("front@example.mn", 422, "POST", task+"/decision", `{"decision":"approved"}`); o.get("details", 0, "code") != "UNPAID" {
		t.Fatalf("%v", o)
	}
	w.person("front@example.mn", 200, "POST", task+"/cash", `{"receipt":"R-1"}`)
	w.person("front@example.mn", 200, "POST", task+"/decision", `{"decision":"approved"}`)
	if got := w.state("a", id); got != stateApproved {
		t.Fatal(got)
	}
}

func TestMoneyThatIsOwedAfterTheDecisionIsTakenAtTheDesk(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		first, second := human("first", "second"), human("second", theEnd)
		first.Cash = true
		simple(first, second)(s)
		s.Registrations[0].Fees = []*Fee{{ID: "fee", Name: Text{"": "Fee"}, Currency: "MNT", Amount: 10, Before: theEnd}}
	})
	id := w.apply("a", `{"number_of":3}`)
	first := "/v1/work/tasks/" + w.task("first")
	w.person("front@example.mn", 200, "POST", first+"/decision", `{"decision":"approved"}`)
	w.person("front@example.mn", 409, "POST", first+"/cash", `{"receipt":"R-1"}`) // nothing is owed yet
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("second")+"/decision", `{"decision":"approved"}`)
	if got := w.state("a", id); got != statePayment {
		t.Fatal(got)
	}
	if o := w.person("front@example.mn", 200, "GET", "/v1/work/tasks?state=payment", ""); o.len("tasks") != 1 || "/v1/work/tasks/"+o.str("tasks", 0, "id") != first {
		t.Fatalf("only the desk that takes money: %v", o)
	}
	w.person("front@example.mn", 409, "PATCH", first, `{"values":{"number_of":4}}`)
	w.person("front@example.mn", 200, "POST", first+"/cash", `{"receipt":"R-1"}`)
	if got := w.state("a", id); got != stateApproved {
		t.Fatal(got)
	}
	if o := w.person("front@example.mn", 200, "GET", "/v1/work/tasks?state=payment", ""); o.len("tasks") != 0 {
		t.Fatalf("%v", o)
	}
}

func TestCashAtTheDesk(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		desk := human("desk", theEnd)
		desk.Cash = true
		simple(desk)(s)
		s.Registrations[0].Fees = []*Fee{{ID: "fee", Name: Text{"": "Fee"}, Currency: "MNT", Formula: "number_of * 2.5", Before: theEnd}}
	})
	id := w.apply("a", `{"number_of":3}`)
	task := "/v1/work/tasks/" + w.task("desk")
	w.person("front@example.mn", 400, "POST", task+"/cash", `{"receipt":" "}`)
	if o := w.person("front@example.mn", 200, "POST", task+"/cash", `{"receipt":"R-1"}`); o.get("fees", 0, "paid") != true {
		t.Fatalf("%v", o.get("fees"))
	}
	w.person("front@example.mn", 409, "POST", task+"/cash", `{"receipt":"R-2"}`)
	w.person("front@example.mn", 200, "POST", task+"/decision", `{"decision":"approved"}`)
	if got := w.state("a", id); got != stateApproved {
		t.Fatal(got)
	}
}

func TestATrialIsNobodys(t *testing.T) {
	w := newWorld(t)
	real := w.neighbour("registry", func(int, *http.Request, string) (int, string) { return 200, `{"name":"real"}` })
	test := w.neighbour("registry-test", func(int, *http.Request, string) (int, string) { return 200, `{"name":"test"}` })
	w.do(201, "POST", "/v1/services", string(encode(example(t, func(s *Service) {
		desk := human("desk", theEnd)
		simple(desk)(s)
		s.Registrations[0].Fees = []*Fee{{ID: "fee", Name: Text{"": "Fee"}, Currency: "MNT", Amount: 5}}
		s.Screens[0].Elements = append(s.Screens[0].Elements, &Element{ID: "ask", Type: typeButton, Label: Text{"": "Ask"}, Action: "ask"})
		s.Actions = []*Action{{ID: "ask", Name: Text{"": "Ask"}, Steps: []*Step{{Do: doCall, Connection: "registry", Method: "GET", Path: "/", Save: []Pair{{"found", "answer.name"}}}, {Do: doSay, Text: Text{"": "Found {found}"}}}}}
	}))))
	id := w.do(201, "POST", "/v1/services/simple/trial", `{}`).str("application", "id")
	at := "/v1/trial/applications/" + id
	o := w.do(200, "POST", at+"/actions/ask", `{"values":{"number_of":1}}`)
	if o.get("state", "values", "found") != "test" || o.str("did", "say", 0) != "Found test" || real.Load() != 0 || test.Load() != 1 {
		t.Fatalf("a trial does not ask the real one: %v", o)
	}
	w.do(201, "POST", at+"/payments", `{}`)
	w.do(200, "POST", at+"/send", `{"confirmed":true}`)
	w.person("a", 404, "GET", "/v1/my/applications/"+id, "")
	if o := w.do(200, "GET", "/v1/overview", ""); o.get("pending") != 0.0 {
		t.Fatalf("it is not counted: %v", o)
	}
	if o := w.do(200, "GET", "/applications", ""); o.len("all") != 0 {
		t.Fatalf("nor listed: %v", o)
	}
	w.do(404, "GET", "/services/simple", "")
}

func TestTheOldVersionStaysForWhatWasBegun(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(simple(human("old", theEnd)))
	id := w.person("a", 201, "POST", "/v1/my/applications", `{"service":"simple"}`).str("application", "id")
	w.publish(simple(human("new", theEnd)))
	w.person("a", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	if got := w.open(); got != "old" {
		t.Fatal(got)
	}
	w.apply("a", `{}`)
	if got := w.open(); got != "new old" {
		t.Fatal(got)
	}
	s := w.do(200, "GET", "/v1/services/simple", "")
	if s.len("versions") != 2 {
		t.Fatalf("%v", s.get("versions"))
	}
	body := string(encode(s.get("service")))
	w.do(200, "PUT", "/v1/services/simple?changedAt="+url.QueryEscape(s.str("changedAt")), body)
	w.do(409, "PUT", "/v1/services/simple?changedAt="+url.QueryEscape(s.str("changedAt")), body)
	w.do(409, "DELETE", "/v1/services/simple", "")
	w.do(200, "PUT", "/v1/services/simple/enabled", `{"enabled":false}`)
	w.person("a", 404, "POST", "/v1/my/applications", `{"service":"simple"}`)
}

func TestWhatServicesShare(t *testing.T) {
	w := newWorld(t)
	uses := func(s *Service) {
		simple(human("desk", theEnd))(s)
		s.Registrations[0].Entity = "tax"
		s.Screens[0].Elements = append(s.Screens[0].Elements, &Element{ID: "town", Type: "select", Label: Text{"": "Town"}, Catalog: "towns"})
	}
	w.do(201, "POST", "/v1/services", string(encode(example(t, uses))))
	if o := w.do(422, "POST", "/v1/services/simple/publish", ""); o.len("details") != 2 {
		t.Fatalf("neither is there: %v", o)
	}
	w.do(200, "PUT", "/v1/institutions/ministry", `{"name":"Ministry"}`)
	w.do(200, "PUT", "/v1/institutions/tax", `{"name":{"mn":"Татвар"},"parent":"ministry"}`)
	w.do(400, "PUT", "/v1/institutions/ministry", `{"name":"Ministry","parent":"tax"}`)
	w.do(409, "DELETE", "/v1/institutions/ministry", "")
	w.do(400, "PUT", "/v1/catalogs/towns", `{"options":[{"value":"a"},{"value":"a"}]}`)
	w.do(200, "PUT", "/v1/catalogs/towns", `{"title":"Towns","options":[{"value":"ub","label":"Ulaanbaatar"}]}`)
	w.do(200, "POST", "/v1/services/simple/publish", "")
	w.do(409, "DELETE", "/v1/catalogs/towns", "")
	w.do(409, "DELETE", "/v1/institutions/tax", "")
	form := w.person("a", 200, "GET", "/v1/my/services/simple", "")
	if form.str("screens", 0, "elements", 2, "options", 0, "label") != "Ulaanbaatar" || form.str("registrations", 0, "entity", "mn") != "Татвар" {
		t.Fatalf("%v", form)
	}
	id := w.apply("a", `{"town":"ub"}`)
	if o := w.person("a", 200, "GET", "/v1/my/applications/"+id, ""); o.len("state", "faults") != 0 {
		t.Fatalf("%v", o.get("state"))
	}
}

func TestSystemsSeeWhatIsTheirs(t *testing.T) {
	w := newWorld(t)
	w.publish(simple(human("desk", theEnd)))
	_, one := w.Key(permApply)
	_, two := w.Key(permApply)
	as := headers{headerPerson: "a"}
	id := w.read(w.as(one, as, 201, "POST", "/v1/my/applications", `{"service":"simple"}`)).str("application", "id")
	w.as(one, as, 200, "GET", "/v1/my/applications/"+id, "")
	w.as(two, as, 404, "GET", "/v1/my/applications/"+id, "")
	w.as(two, as, 404, "GET", "/applications/"+id, "")
	w.as(one, as, 200, "GET", "/applications/"+id, "")
	w.as(one, headers{headerPerson: "b"}, 404, "GET", "/v1/my/applications/"+id, "")
	w.as(one, nil, 400, "GET", "/v1/my/applications", "")
	w.as("", as, 401, "GET", "/v1/my/applications", "")
	for _, path := range []string{"/v1/work/tasks", "/v1/services", "/v1/overview", "/v1/statistics", "/applications", "/scim/v2/Users", "/v1/connections"} {
		w.as(one, nil, 403, "GET", path, "")
	}
	link := w.read(w.as(one, nil, 200, "POST", "/documents", `{"file":"aGVsbG8="}`)).str("url")
	w.as(one, nil, 200, "GET", link, "")
	w.as(two, nil, 404, "GET", link, "")
}

func TestNothingPersonalIsKeptAsItIs(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(nil)
	id := w.draft("УБ-CITIZEN-77")
	w.paid(id)
	w.person("УБ-CITIZEN-77", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	w.person("УБ-CITIZEN-77", 201, "POST", "/v1/my/applications/"+id+"/messages", `{"text":"Нууц үг"}`)
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("front")+"/decision", `{"decision":"rejected","note":"Нууц шалтгаан"}`)
	for _, table := range []string{"applications", "documents", "tasks", "messages", "notices", "payments", "log"} {
		var text string
		if err := w.DB().QueryRow(context.Background(), `SELECT coalesce(string_agg(t::text, E'\n'), '') FROM `+table+` t`).Scan(&text); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"Тэнгэр", "a@example.mn", "9911-2233", "Нууц", "lease.pdf"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s has %q as it is", table, secret)
			}
		}
		if strings.Contains(text, "CITIZEN-77") {
			t.Errorf("%s says who the applicant is", table)
		}
	}
	// The same through GovStack's API.
	t.Setenv(envAddress, "https://register.example.mn")
	w.publish(simple(human("desk", theEnd)))
	_, portal := w.Key(permApply)
	for _, key := range []string{portal, w.key} {
		as := headers{headerPerson: "УБ-CITIZEN-88"}
		link := w.read(w.as(key, as, 200, "POST", "/documents", `{"file":"aGVsbG8="}`)).str("url")
		w.as(key, as, 200, "GET", link, "")
		w.as(key, as, 200, "POST", "/services/simple/applications", `{"applicantId":"УБ-CITIZEN-88","applicationName":"x","documentUrls":["`+link+`"]}`)
		w.as(key, as, 200, "GET", link, "")
	}
	for _, table := range []string{"applications", "documents", "tasks", "log"} {
		if n := w.count(`SELECT count(*) FROM ` + table + ` t WHERE t::text LIKE '%CITIZEN-88%'`); n > 0 {
			t.Errorf("%s says who the applicant is", table)
		}
	}
	link := w.person("front@example.mn", 200, "POST", "/documents", `{"file":"aGVsbG8="}`).str("url")
	if w.count(`SELECT count(*) FROM documents WHERE created_by = 'front@example.mn' AND id::text = $1`, link[len(link)-36:]) != 1 {
		t.Error("an official is known by their user name")
	}
	for _, sql := range []string{`UPDATE log SET actor = 'x'`, `DELETE FROM log`, `TRUNCATE log`} {
		if _, err := w.DB().Exec(context.Background(), sql); err == nil {
			t.Errorf("%s went through", sql)
		}
	}
	if err := w.g.clean(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestGovStackAPI(t *testing.T) {
	w := newWorld(t)
	w.people()
	t.Setenv(envAddress, "https://register.example.mn")
	w.publish(payFirst)
	list := w.do(200, "GET", "/services", "")
	service := list.str("all", 0, "id")
	if o := w.do(200, "GET", "/services?name=nothing", ""); o.len("all") != 0 {
		t.Fatal(o)
	}
	forms := w.do(200, "GET", "/services/"+service+"/eForms", "")
	if forms.len("all") != 8 {
		t.Fatalf("five screens and three roles: %v", forms)
	}
	form := w.do(200, "GET", "/eForms/"+forms.str("all", 1, "eFormId"), "")
	if form.str("schema", "properties", "owners", "items", "properties", "share", "type") != "number" {
		t.Fatalf("%v", form)
	}
	links := []string{}
	for _, d := range []string{"charter", "lease"} {
		links = append(links, w.do(200, "POST", "/documents?additionalMetadata="+d, `{"file":"`+base64.StdEncoding.EncodeToString([]byte(pdf))+`"}`).str("url"))
	}
	var in object
	if err := json.Unmarshal([]byte(answered), &in); err != nil {
		t.Fatal(err)
	}
	send := func(status int, data any) object {
		return w.do(status, "POST", "/services/business/applications", string(encode(map[string]any{"applicantId": "a", "formData": map[string]any{"data": data}, "documentUrls": links})))
	}
	send(422, in["values"]) // it is not paid
	w.publish(func(s *Service) {
		for _, x := range s.Registrations {
			x.Fees = nil
		}
	})
	o := send(200, in["values"])
	id := o.str("fileId")
	if o.str("status", "code") != "PENDING" || o.len("applicationData", "documentUrls") != 2 {
		t.Fatalf("%v", o)
	}
	form2 := url.Values{"applicantId": {"b"}}.Encode()
	w.as(w.key, headers{"Content-Type": "application/x-www-form-urlencoded"}, 422, "POST", "/services/business/applications", form2)
	w.do(400, "POST", "/services/business/applications", `{}`)
	if o := w.do(200, "GET", "/applications?applicantId=a&serviceId="+service, ""); o.len("all") != 1 || o.str("all", 0, "eformId") == "" {
		t.Fatalf("%v", o)
	}
	w.do(200, "PUT", "/applications/"+id, `{"applicantId":"a","formData":{"data":{"phone":"8800-1111"}}}`)
	tasks := w.do(200, "GET", "/tasks?fileId="+id, "")
	if tasks.len("all") != 1 {
		t.Fatalf("%v", tasks)
	}
	if o := w.person("inspector@example.mn", 200, "GET", "/tasks", ""); o.len("all") != 0 {
		t.Fatalf("an operator sees their own: %v", o)
	}
	at := "/tasks/" + tasks.str("all", 0, "taskId")
	if o := w.do(200, "GET", at, ""); o.str("data", "phone") != "8800-1111" {
		t.Fatalf("%v", o)
	}
	if o := w.do(200, "POST", at+"/complete", `{"data":{"decision":"rejected","note":"no"}}`); o.str("status", "code") != "REJECTED" {
		t.Fatalf("%v", o)
	}
	w.do(200, "POST", at+"/complete", `{"data":{"decision":"rejected"}}`) // the first answer was lost
	w.do(409, "POST", at+"/complete", `{"data":{}}`)
	w.do(400, "GET", "/data/statistics", "")
	member := headers{"Information-Mediator-Client": "MN/GOV/100/stat"}
	rec := w.as(w.key, member, 200, "GET", "/data/statistics?timeframe=month&registrationName=Хүнсний%20зөвшөөрөл", "")
	if o := w.read(rec); o.get("all", 0, "rejected") != 1.0 || o.get("all", 0, "references", "timeframeMonth") != true {
		t.Fatalf("%v", o)
	}
	w.as(w.key, member, 404, "GET", "/data/statistics?registrationName=none", "")
	w.as(w.key, member, 400, "GET", "/data/statistics?startDate=yesterday", "")
}

func TestApplicantsAreTold(t *testing.T) {
	w := newWorld(t)
	w.people()
	var sent string
	w.neighbour("messaging", func(_ int, _ *http.Request, body string) (int, string) { sent = body; return 202, `{}` })
	w.do(200, "PUT", "/v1/settings", `{"logDays":365,"draftDays":90,"notify":{"connection":"messaging","channel":"email"}}`)
	w.publish(nil)
	id := w.draft("a")
	w.paid(id)
	w.person("a", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("front")+"/decision", `{"decision":"rejected","note":"Нууц шалтгаан"}`)
	if err := w.g.sendNotices(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, `"address":"a@example.mn"`) || strings.Contains(sent, "Нууц") || w.count(`SELECT count(*) FROM notices`) != 0 {
		t.Fatalf("they are told that it was decided, and not why: %s", sent)
	}
}

func TestReadingACodeFromAPicture(t *testing.T) {
	w := newWorld(t)
	code, err := qrcode.NewQRCodeWriter().Encode("https://register.example.mn/verify/ABCD", gozxing.BarcodeFormat_QR_CODE, 300, 300, nil)
	if err != nil {
		t.Fatal(err)
	}
	var picture bytes.Buffer
	if err := png.Encode(&picture, code); err != nil {
		t.Fatal(err)
	}
	o := w.do(200, "POST", "/v1/work/scan", `{"image":"`+base64.StdEncoding.EncodeToString(picture.Bytes())+`"}`)
	if o.str("text") != "https://register.example.mn/verify/ABCD" {
		t.Fatal(o)
	}
	w.do(400, "POST", "/v1/work/scan", `{"image":"aGVsbG8="}`)
	blank := func(x, y int) string {
		var b bytes.Buffer
		if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, x, y))); err != nil {
			t.Fatal(err)
		}
		return `{"image":"` + base64.StdEncoding.EncodeToString(b.Bytes()) + `"}`
	}
	w.do(422, "POST", "/v1/work/scan", blank(4080, 3072)) // as large as a camera makes
	w.do(400, "POST", "/v1/work/scan", blank(4080, 4080))

	// While as many as can be are read, the next one waits.
	for range scansAtOnce {
		w.g.scans <- struct{}{}
	}
	done := make(chan bool)
	go func() {
		req := httptest.NewRequest("POST", "/v1/work/scan", strings.NewReader(blank(100, 100)))
		req.Header.Set("Authorization", "Bearer "+w.key)
		w.Router.ServeHTTP(httptest.NewRecorder(), req)
		done <- true
	}()
	select {
	case <-done:
		t.Fatal("it did not wait")
	case <-time.After(300 * time.Millisecond):
	}
	<-w.g.scans
	<-done
	<-w.g.scans
}

// signer is an OpenID Connect provider that signs people in as the test says.
type signer struct {
	*httptest.Server
	key      jose.JSONWebKey
	client   *jose.JSONWebKey
	nonce    string
	claims   map[string]any
	audience string
	subject  string
}

func testKey(t *testing.T) jose.JSONWebKey {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return jose.JSONWebKey{Key: private, KeyID: "k1"}
}

func newSigner(t *testing.T) *signer {
	s := &signer{audience: "client-1", subject: "person-1", claims: map[string]any{"name": "Бат", "email": "bat@example.mn"}}
	s.key = testKey(t)
	sign := func(v map[string]any) string {
		by, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: s.key}, nil)
		if err != nil {
			t.Error(err)
		}
		text, err := jwt.Signed(by).Claims(v).Serialize()
		if err != nil {
			t.Error(err)
		}
		return text
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token", "userinfo_endpoint": s.URL + "/me", "jwks_uri": s.URL + "/keys", "end_session_endpoint": s.URL + "/end"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{s.key.Public()}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		assertion, err := jwt.ParseSigned(r.FormValue("client_assertion"), []jose.SignatureAlgorithm{jose.ES256})
		var c jwt.Claims
		if err != nil || assertion.Claims(s.client.Key, &c) != nil || c.Subject != "client-1" || r.FormValue("code") != "good" || len(r.FormValue("code_verifier")) != 43 {
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "at", "id_token": sign(map[string]any{"iss": s.URL, "sub": "person-1", "aud": s.audience, "exp": time.Now().Add(time.Minute).Unix(), "nonce": s.nonce})})
	})
	mux.HandleFunc("/me", func(w http.ResponseWriter, _ *http.Request) {
		s.claims["sub"] = s.subject
		e, err := jose.NewEncrypter(jose.A256GCM, jose.Recipient{Algorithm: jose.ECDH_ES_A256KW, Key: s.client.Key}, nil)
		if err != nil {
			t.Error(err)
			return
		}
		object, err := e.Encrypt([]byte(sign(s.claims)))
		if err != nil {
			t.Error(err)
			return
		}
		text, _ := object.CompactSerialize()
		w.Header().Set("Content-Type", "application/jwt")
		_, _ = io.WriteString(w, text)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func TestSigningInAtThePortal(t *testing.T) {
	w := newWorld(t)
	t.Setenv(envAddress, "https://register.example.mn")
	w.publish(nil)
	op := newSigner(t)
	w.as("", nil, 409, "GET", "/portal/signin", "")
	set := w.do(200, "PUT", "/v1/settings", fmt.Sprintf(`{"logDays":365,"draftDays":90,"signIn":{"issuer":%q,"clientId":"client-1"}}`, op.URL))
	op.client = &jose.JSONWebKey{}
	if err := json.Unmarshal(encode(set.get("publicKey")), op.client); err != nil || !op.client.IsPublic() {
		t.Fatalf("only the public half is shown: %v %v", err, set)
	}
	if again := w.do(200, "GET", "/v1/settings", ""); again.str("publicKey", "x") != set.str("publicKey", "x") {
		t.Fatal("the key stays the same")
	}

	// begin goes off to sign in, and gives the state and the cookie.
	begin := func() (state, cookie string) {
		rec := w.as("", nil, 303, "GET", "/portal/signin?service=business", "")
		to, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		op.nonce = to.Query().Get("nonce")
		if to.Query().Get("redirect_uri") != "https://register.example.mn/portal/callback" || !strings.Contains(to.Query().Get("claims"), "email") {
			t.Fatal(to)
		}
		set := rec.Header().Get("Set-Cookie")
		if !strings.HasPrefix(set, "__Host-registration-signin=") || !strings.Contains(set, "HttpOnly") || !strings.Contains(set, "Secure") {
			t.Fatal(set)
		}
		return to.Query().Get("state"), strings.Split(set, ";")[0]
	}
	back := func(cookie, query string) (to, session string) {
		rec := w.as("", headers{"Cookie": cookie}, 303, "GET", "/portal/callback?"+query, "")
		for _, c := range rec.Header().Values("Set-Cookie") {
			if strings.HasPrefix(c, "__Host-registration-session=") {
				session = strings.Split(c, ";")[0]
			}
		}
		return strings.TrimPrefix(rec.Header().Get("Location"), "https://register.example.mn/portal"), session
	}
	refused := func(name, want string, prepare func(state, cookie string) (string, string)) {
		cookie, query := prepare(begin())
		if to, session := back(cookie, query); to != want || session != "" {
			t.Errorf("%s: went to %q with %q", name, to, session)
		}
		op.audience, op.subject = "client-1", "person-1"
	}
	refused("another browser", "?signin=again", func(state, _ string) (string, string) { return "", "code=good&state=" + state })
	refused("another state", "?signin=again", func(_, cookie string) (string, string) { return cookie, "code=good&state=x" })
	refused("said no", "?signin=refused", func(state, cookie string) (string, string) { return cookie, "error=access_denied&state=" + state })
	refused("a wrong code", "?signin=failed", func(state, cookie string) (string, string) { return cookie, "code=bad&state=" + state })
	refused("an old nonce", "?signin=failed", func(state, cookie string) (string, string) {
		op.nonce = "old"
		return cookie, "code=good&state=" + state
	})
	refused("a token for another", "?signin=failed", func(state, cookie string) (string, string) {
		op.audience = "client-2"
		return cookie, "code=good&state=" + state
	})
	refused("somebody else's data", "?signin=failed", func(state, cookie string) (string, string) {
		op.subject = "person-2"
		return cookie, "code=good&state=" + state
	})
	refused("from another provider", "?signin=again", func(state, cookie string) (string, string) {
		return cookie, "code=good&iss=https://evil.example&state=" + state
	})

	state, cookie := begin()
	to, session := back(cookie, "code=good&state="+state)
	if to != "#/service/business" || session == "" {
		t.Fatalf("%q %q", to, session)
	}
	if to, _ := back(cookie, "code=good&state="+state); to != "?signin=again" {
		t.Fatal("a state is used once")
	}
	in := headers{"Cookie": session, headerPortal: "1"}
	if me := w.read(w.as("", headers{"Cookie": session}, 200, "GET", "/portal/api/me", "")); me.str("name") != "Бат" {
		t.Fatal(me)
	}
	w.as("", nil, 401, "GET", "/portal/api/applications", "")
	w.as("", headers{"Cookie": session}, 403, "POST", "/portal/api/applications", `{"service":"business"}`)
	o := w.read(w.as("", in, 201, "POST", "/portal/api/applications", `{"service":"business"}`))
	if o.str("state", "values", "email") != "bat@example.mn" {
		t.Fatalf("the form has what the sign-in says: %v", o.get("state"))
	}
	w.person("person-1", 404, "GET", "/v1/my/applications/"+o.str("application", "id"), "")
	// The provider remembers the person too, and is shown who leaves.
	out, err := url.Parse(w.read(w.as("", in, 200, "POST", "/portal/api/signout", "")).str("goto"))
	if err != nil || out.Path != "/end" || out.Query().Get("post_logout_redirect_uri") != "https://register.example.mn/portal" || strings.Count(out.Query().Get("id_token_hint"), ".") != 2 {
		t.Errorf("signing out goes to %v %v", out, err)
	}
	w.as("", in, 401, "GET", "/portal/api/applications", "")
}

// certified makes the only registration give a certificate, which says a value.
func certified(s *Service) {
	s.Documents = append(s.Documents, &Document{ID: "paper", Name: Text{"": "Paper"}})
	s.Templates = []*Template{{ID: "t", Name: Text{"": "T"}, Items: []*Item{{Type: "text", Text: Text{"": "{certificate.number} {number_of}"}}}}}
	s.Registrations[0].Results = []*Result{{Document: "paper", Template: "t"}}
}

func fee(id, before string, amount float64) *Fee {
	return &Fee{ID: id, Name: Text{"": id}, Currency: "MNT", Amount: amount, Before: before}
}

// results are the certificates that an applicant has. Each of them counts.
func (w *world) results(who, id string) []object {
	w.t.Helper()
	out := []object{}
	all, _ := w.person(who, 200, "GET", "/v1/my/applications/"+id, "").get("documents").([]any)
	for _, one := range all {
		d := object(one.(map[string]any))
		if d.get("result") != true {
			continue
		}
		if c := w.read(w.as("", nil, 200, "GET", "/v1/verify/"+d.str("code"), "")); c.str("state") != "valid" {
			w.t.Fatalf("%v", c)
		}
		out = append(out, d)
	}
	return out
}

// pay notes a payment that came in, and lets the application go on.
func (w *world) pay(id, fee, currency string, amount int) {
	w.t.Helper()
	w.exec(`INSERT INTO payments (application_id, fees, currency, amount, method, state, created_by, paid_at) VALUES ($1, $2, $3, $4, 'online', 'paid', 'test', now())`, id, fmt.Sprintf(`[{"fee":%q,"registration":"only","amount":%d}]`, fee, amount), currency, amount)
	if err := w.g.InTx(context.Background(), func(tx pgx.Tx) error {
		a, err := w.g.application(context.Background(), tx, id, forUpdate)
		if err != nil {
			return err
		}
		return w.g.paidUp(context.Background(), tx, a, itself)
	}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) sendBack(role string) {
	w.t.Helper()
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task(role)+"/decision", `{"decision":"sentBack","note":"?"}`)
}

func TestACertificateIsHandedOverWhenItIsPaidFor(t *testing.T) {
	for name, gives := range map[string][]string{"by a role": {"paper"}, "at the end": nil} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.people()
			w.publish(func(s *Service) {
				desk := human("desk", theEnd)
				desk.Cash, desk.Gives = true, gives
				simple(desk)(s)
				certified(s)
				euros := fee("second", theEnd, 5)
				euros.Currency = "EUR"
				s.Registrations[0].Fees = []*Fee{fee("first", theEnd, 5000), euros}
			})
			id := w.apply("a", `{"number_of":3}`)
			task := "/v1/work/tasks/" + w.task("desk")
			w.approve("desk")
			var code string
			var print []byte
			made := func() {
				t.Helper()
				var c string
				var p []byte
				if err := w.DB().QueryRow(context.Background(), `SELECT code, sha256 FROM documents WHERE application_id = $1 AND result`, id).Scan(&c, &p); err != nil {
					t.Fatal(err)
				}
				if code != "" && (c != code || !bytes.Equal(p, print)) {
					t.Fatal("it is made once")
				}
				code, print = c, p
			}
			made()
			for _, currency := range []string{"MNT", "EUR"} {
				if got := w.state("a", id); got != statePayment || len(w.results("a", id)) != 0 {
					t.Fatalf("%s is not paid, it is %s, and the certificate is there", currency, got)
				}
				w.as("", nil, 404, "GET", "/v1/verify/"+code, "")
				if o := w.person("a", 200, "GET", "/v1/my/applications/"+id, ""); o.get("due", "currency") != currency {
					t.Fatalf("%v", o.get("due"))
				}
				w.person("front@example.mn", 200, "POST", task+"/cash", `{"receipt":"R-1"}`)
				made()
			}
			if all := w.results("a", id); w.state("a", id) != stateApproved || len(all) != 1 || all[0].str("code") != code {
				t.Fatalf("it is paid: %v", all)
			}
			if n := w.count(`SELECT count(*) FROM log WHERE application_id = $1 AND action = 'result given'`, id); n != 1 {
				t.Fatalf("it is handed over once, not %d times", n)
			}
		})
	}
}

func TestACertificateThatWaitedIsWhatTheRoleGave(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		first := human("first", "second")
		first.Gives = []string{"paper"}
		simple(first, human("second", theEnd))(s)
		certified(s)
		s.Registrations[0].Fees = []*Fee{fee("last", theEnd, 5)}
	})
	print := func(id string) (p []byte) {
		t.Helper()
		if err := w.DB().QueryRow(context.Background(), `SELECT sha256 FROM documents WHERE application_id = $1 AND result`, id).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	id := w.apply("a", `{"number_of":3}`)
	w.approve("first")
	was := print(id)
	if o := w.person("a", 200, "GET", "/v1/my/applications/"+id, ""); o.get("due", "amount") != 5.0 || len(w.results("a", id)) != 0 {
		t.Fatalf("it can be paid now that a certificate waits for it: %v", o.get("due"))
	}
	w.sendBack("second")
	w.person("a", 200, "PATCH", "/v1/my/applications/"+id, `{"values":{"number_of":4}}`)
	w.pay(id, "last", "MNT", 5) // while it is with the applicant
	if len(w.results("a", id)) != 0 {
		t.Fatal("it goes on when it is sent")
	}
	w.person("a", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	if len(w.results("a", id)) != 1 || !bytes.Equal(print(id), was) {
		t.Fatal("it is handed over as it was when the role gave it")
	}
	w.approve("second")
	if w.state("a", id) != stateApproved || !bytes.Equal(print(id), was) {
		t.Fatal("and it stays so")
	}

	// Another role rejects it, and what was given is paid for after that.
	id = w.apply("b", `{}`)
	w.approve("first")
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("second")+"/decision", `{"decision":"rejected","note":"no"}`)
	if len(w.results("b", id)) != 0 {
		t.Fatal("it is not paid")
	}
	w.pay(id, "last", "MNT", 5)
	if len(w.results("b", id)) != 1 || w.state("b", id) != stateRejected {
		t.Fatal("it is paid")
	}
}

func TestACertificateWaitsForEveryFeeThatIsDue(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		first, office, desk := human("first", "office", "desk"), human("office", "last"), human("desk", "last")
		office.Gives, desk.Cash = []string{"paper"}, true
		last := human("last", theEnd)
		last.WaitForOthers = true
		simple(first, office, desk, last)(s)
		certified(s)
		middle := &Fee{ID: "middle", Name: Text{"": "Middle"}, Currency: "MNT", Formula: "number_of", Before: "office"}
		some := fee("some", "", 7)
		some.When = &Condition{Field: "number_of", Op: ">", Value: 100}
		s.Registrations[0].Fees = []*Fee{middle, some, fee("later", "last", 9)}
	})
	id := w.apply("a", `{"number_of":10}`)
	w.approve("first")
	w.pay(id, "middle", "MNT", 10)
	w.sendBack("office")
	// More is asked for than was paid, before a role that had it, and a fee that did not apply does now.
	w.person("a", 200, "PATCH", "/v1/my/applications/"+id, `{"values":{"number_of":200}}`)
	w.person("a", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	if got := w.open(); got != "desk" {
		t.Fatalf("the office waits for the rest: %s", got)
	}
	w.pay(id, "middle", "MNT", 190)
	w.approve("office")
	if len(w.results("a", id)) != 0 {
		t.Fatal("the desk has not had its money")
	}
	w.pay(id, "some", "MNT", 7)
	if len(w.results("a", id)) != 1 || w.open() != "desk" {
		t.Fatal("what is to be paid before a later role does not hold it up")
	}
	w.approve("desk")
	w.pay(id, "later", "MNT", 9)
	w.approve("last")
	if got := w.state("a", id); got != stateApproved {
		t.Fatal(got)
	}

	// A role that had it is not asked again, and its fee grew.
	id = w.apply("b", `{"number_of":10}`)
	w.approve("first")
	w.pay(id, "middle", "MNT", 10)
	w.approve("office")
	w.approve("desk")
	w.pay(id, "later", "MNT", 9)
	w.sendBack("last")
	w.person("b", 200, "PATCH", "/v1/my/applications/"+id, `{"values":{"number_of":30}}`)
	w.person("b", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	w.approve("last")
	if o := w.person("b", 200, "GET", "/v1/my/applications/"+id, ""); o.str("application", "state") != statePayment || o.get("due", "amount") != 20.0 {
		t.Fatalf("the rest can be paid: %v", o.get("due"))
	}
	w.pay(id, "middle", "MNT", 20)
	if got := w.state("b", id); got != stateApproved || len(w.results("b", id)) != 1 {
		t.Fatal(got)
	}
}

func TestAFeeThatNobodyCanWorkOutKeepsItFromEnding(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		desk := human("desk", theEnd)
		simple(desk)(s)
		certified(s)
		desk.Elements = []*Element{{ID: "size", Type: typeNumber, Label: Text{"": "Size"}}}
		s.Registrations[0].Fees = []*Fee{{ID: "last", Name: Text{"": "Last"}, Currency: "MNT", Formula: "size * 2", Before: theEnd}}
	})
	id := w.apply("a", `{}`)
	task := "/v1/work/tasks/" + w.task("desk")
	if o := w.person("front@example.mn", 422, "POST", task+"/decision", `{"decision":"approved"}`); o.get("details", 0, "code") != "FEE" {
		t.Fatalf("%v", o)
	}
	w.person("front@example.mn", 200, "POST", task+"/decision", `{"decision":"approved","values":{"size":4}}`)
	if got := w.state("a", id); got != statePayment {
		t.Fatal(got)
	}
	// Another system corrects it, and there is nothing to pay.
	w.do(200, "PUT", "/applications/"+id, `{"applicantId":"a","formData":{"data":{"size":0}}}`)
	if got := w.state("a", id); got != stateApproved || len(w.results("a", id)) != 1 {
		t.Fatal(got)
	}
}

func TestTheExampleGivesNothingWhileItsFeeIsDue(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(nil)
	id := w.draft("a")
	mine := "/v1/my/applications/" + id
	w.person("a", 200, "PATCH", mine, `{"values":{"area":1}}`)
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	front := "/v1/work/tasks/" + w.task("front")
	w.person("front@example.mn", 200, "POST", front+"/cash", `{"receipt":"R1"}`)
	w.person("front@example.mn", 200, "POST", front+"/decision", `{"decision":"approved"}`)
	registrar := "/v1/work/tasks/" + w.task("registrar")
	w.person("registrar@example.mn", 200, "POST", registrar+"/claim", "")
	w.person("registrar@example.mn", 200, "POST", registrar+"/decision", `{"decision":"approved"}`)
	w.person("inspector@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("inspector")+"/decision", `{"decision":"sentBack","note":"?"}`)
	w.person("a", 200, "PATCH", mine, `{"values":{"area":1000}}`)
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	inspector := "/v1/work/tasks/" + w.task("inspector")
	w.person("inspector@example.mn", 200, "POST", inspector+"/originals/health", `{"seen":true}`)
	w.person("inspector@example.mn", 200, "POST", inspector+"/documents", upload("food_permit", "permit.pdf", pdf))
	w.person("inspector@example.mn", 200, "POST", inspector+"/decision", `{"decision":"approved","values":{"inspected_on":"2026-01-05","clean":true}}`)
	if got := w.state("a", id); got != statePayment || len(w.results("a", id)) != 1 {
		t.Fatalf("the company's certificate was paid for, and the permit was not: %s", got)
	}
	w.person("front@example.mn", 200, "POST", front+"/cash", `{"receipt":"R2"}`)
	if got := w.state("a", id); got != stateApproved || len(w.results("a", id)) != 2 {
		t.Fatal(got)
	}
	w.person("a", 200, "GET", mine, "")
}

func TestACorrectedApplicationGoesToWhomItConcernsNow(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		clerk, inspector := human("clerk", theEnd), human("inspector", theEnd)
		clerk.Registrations, inspector.Registrations, inspector.Gives = []string{"only"}, []string{"danger"}, []string{"paper"}
		simple(human("first", "clerk", "inspector"), clerk, inspector)(s)
		certified(s)
		s.Registrations = append(s.Registrations, &Registration{ID: "danger", Name: Text{"": "Danger"}, Optional: "all", Results: s.Registrations[0].Results})
		s.Registrations[0].Results = nil
	})
	id := w.apply("a", `{}`)
	mine := "/v1/my/applications/" + id
	again := func(change string) {
		t.Helper()
		w.sendBack("clerk")
		w.person("a", 200, "PATCH", mine, change)
		w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	}
	w.approve("first")
	for _, step := range []struct{ change, open string }{
		{`{"chosen":["danger"]}`, "clerk inspector"},
		{`{"chosen":[]}`, "clerk"},
		{`{"chosen":["danger"]}`, "clerk inspector"}, // it had it, and never decided
	} {
		again(step.change)
		if got := w.open(); got != step.open {
			t.Fatalf("after %s it is at %q, want %q", step.change, got, step.open)
		}
	}
	w.approve("clerk")
	if len(w.results("a", id)) != 0 {
		t.Fatal("only the inspector gives it")
	}
	w.approve("inspector")
	if got := w.state("a", id); got != stateApproved || len(w.results("a", id)) != 1 {
		t.Fatal(got)
	}
}

func TestARoleThatACorrectionNeedsComesBeforeThoseAfterIt(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		clerk, director := human("clerk", "director"), human("director", "last")
		director.When = &Condition{Field: "number_of", Op: ">", Value: 100}
		clerk.Rejected = &Outcome{To: []string{"last"}}
		simple(clerk, director, human("last", theEnd))(s)
	})
	id := w.apply("a", `{"number_of":5}`)
	mine := "/v1/my/applications/" + id
	w.approve("clerk")
	w.sendBack("last")
	w.person("a", 200, "PATCH", mine, `{"values":{"number_of":500}}`)
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	for _, role := range []string{"director", "last"} {
		if got := w.open(); got != role {
			t.Fatalf("it is at %q, want %q", got, role)
		}
		w.approve(role)
	}
	if got := w.state("a", id); got != stateApproved {
		t.Fatal(got)
	}

	// Where the clerk did not approve, the director is not on the way.
	id = w.apply("b", `{"number_of":500}`)
	w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("clerk")+"/decision", `{"decision":"rejected","note":"no"}`)
	w.sendBack("last")
	w.person("b", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	if got := w.open(); got != "last" {
		t.Fatal(got)
	}
}

func TestWhatTheOfficeAddsIsNotTheApplicantsToGive(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		inspection, director := human("inspection", "director"), human("director", theEnd)
		inspection.Documents = []*Need{{Document: "report", How: "upload"}}
		simple(inspection, director)(s)
		certified(s)
		s.Documents = append(s.Documents, &Document{ID: "report", Name: Text{"": "Report"}}, &Document{ID: "lease", Name: Text{"": "Lease"}})
		s.Registrations[0].Documents = []*Need{{Document: "lease", How: "upload", Optional: true}}
	})
	id := w.person("a", 201, "POST", "/v1/my/applications", `{"service":"simple"}`).str("application", "id")
	mine := "/v1/my/applications/" + id
	for _, document := range []string{"report", "paper", "nothing"} {
		w.person("a", 400, "POST", mine+"/documents", upload(document, "x.pdf", pdf))
	}
	w.person("a", 201, "POST", mine+"/documents", upload("lease", "lease.pdf", pdf))
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	task := "/v1/work/tasks/" + w.task("inspection")
	w.person("front@example.mn", 422, "POST", task+"/decision", `{"decision":"approved"}`)
	w.person("front@example.mn", 200, "POST", task+"/documents", upload("report", "report.pdf", pdf))
	w.approve("inspection")
	w.sendBack("director")
	w.person("a", 400, "POST", mine+"/documents", upload("report", "x.pdf", pdf))
	w.person("a", 201, "POST", mine+"/documents", upload("lease", "lease2.pdf", pdf))
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)

	// The same by GovStack's API: it is there, and is no report.
	t.Setenv(envAddress, "https://register.example.mn")
	link := w.do(200, "POST", "/documents?additionalMetadata=report", `{"file":"aGVsbG8="}`).str("url")
	id = w.do(200, "POST", "/services/simple/applications", `{"applicantId":"b","documentUrls":["`+link+`"]}`).str("fileId")
	if w.count(`SELECT count(*) FROM documents WHERE application_id = $1 AND document = ''`, id) != 1 {
		t.Fatal("an applicant gave the report")
	}
	link = w.do(200, "POST", "/documents?additionalMetadata=report", `{"file":"`+base64.StdEncoding.EncodeToString([]byte(pdf))+`"}`).str("url")
	w.do(200, "PUT", "/applications/"+id, `{"applicantId":"b","documentUrls":["`+link+`"]}`)
	if w.count(`SELECT count(*) FROM documents WHERE application_id = $1 AND document = 'report'`, id) != 1 {
		t.Fatal("an office may give it")
	}
}

func TestAFileBeforeItsApplicationIsHeldToTheSameTypes(t *testing.T) {
	w := newWorld(t)
	t.Setenv(envAddress, "https://register.example.mn")
	w.publish(func(s *Service) {
		simple(human("desk", theEnd))(s)
		s.Documents = []*Document{{ID: "lease", Name: Text{"": "Lease"}, Accept: []string{"application/pdf"}, MaxMB: 1}}
		s.Registrations[0].Documents = []*Need{{Document: "lease", How: "upload"}}
	})
	send := func(status int, media, body string) object {
		t.Helper()
		form := "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"lease\"\r\nContent-Type: " + media + "\r\n\r\n" + body + "\r\n--x--\r\n"
		link := w.read(w.as(w.key, headers{"Content-Type": "multipart/form-data; boundary=x"}, 200, "POST", "/documents?additionalMetadata=lease", form)).str("url")
		return w.do(status, "POST", "/services/simple/applications", `{"applicantId":"a","documentUrls":["`+link+`"]}`)
	}
	for _, bad := range []struct{ media, body, code string }{
		{"text/html", "<script></script>", "FILE_TYPE"},
		{"application/pdf", "<script></script>", "FILE_TYPE"},
		{"application/octet-stream", "<script></script>", "FILE_TYPE"},
		{"application/pdf", pdf + strings.Repeat("x", 1<<20), "FILE_SIZE"},
	} {
		if o := send(400, bad.media, bad.body); o.str("code") != bad.code {
			t.Errorf("%s: %v", bad.media, o)
		}
	}
	for _, media := range []string{"application/pdf", "application/octet-stream"} {
		send(200, media, pdf)
	}
	w.publish(func(s *Service) {
		simple(human("desk", theEnd))(s)
		s.Documents = []*Document{{ID: "lease", Name: Text{"": "Lease"}, Accept: []string{"application/pdf", "application/msword"}}}
		s.Registrations[0].Documents = []*Need{{Document: "lease", How: "upload"}}
	})
	send(200, "application/octet-stream", "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1 a letter")
	if n := w.count(`SELECT count(*) FROM documents WHERE document = 'lease' AND type = 'application/pdf'`); n != 2 {
		t.Fatal(n)
	}
}

// atPortal signs somebody in at the block's own portal, with what they agree to
// share, and gives what their browser sends from then on.
func (w *world) atPortal(op *signer, claims map[string]any) headers {
	w.t.Helper()
	op.claims = claims
	rec := w.as("", nil, 303, "GET", "/portal/signin", "")
	to, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		w.t.Fatal(err)
	}
	op.nonce = to.Query().Get("nonce")
	cookie, _, _ := strings.Cut(rec.Header().Get("Set-Cookie"), ";")
	rec = w.as("", headers{"Cookie": cookie}, 303, "GET", "/portal/callback?code=good&state="+to.Query().Get("state"), "")
	for _, c := range rec.Header().Values("Set-Cookie") {
		if strings.HasPrefix(c, "__Host-registration-session=") {
			session, _, _ := strings.Cut(c, ";")
			return headers{"Cookie": session, headerPortal: "1"}
		}
	}
	w.t.Fatal("nobody is signed in")
	return nil
}

func (w *world) provider() *signer {
	w.t.Helper()
	w.t.Setenv(envAddress, "https://register.example.mn")
	op := newSigner(w.t)
	set := w.do(200, "PUT", "/v1/settings", fmt.Sprintf(`{"logDays":365,"draftDays":90,"signIn":{"issuer":%q,"clientId":"client-1"}}`, op.URL))
	op.client = &jose.JSONWebKey{}
	if err := json.Unmarshal(encode(set.get("publicKey")), op.client); err != nil {
		w.t.Fatal(err)
	}
	return op
}

func TestWhatTheSignInDoesNotSayIsNotTyped(t *testing.T) {
	w := newWorld(t)
	w.people()
	op := w.provider()
	w.publish(func(s *Service) {
		simple(human("desk", theEnd))(s)
		s.Screens[0].Elements = append(s.Screens[0].Elements, &Element{ID: "about", Type: typeBlock, Elements: []*Element{
			{ID: "born", Type: typeDate, Label: Text{"": "Born"}, Claim: "birthdate", Required: true, Rules: &Rules{OlderThan: new(18), Message: Text{"": "Too young"}}},
			{ID: "called", Type: "text", Label: Text{"": "Name"}, Claim: "given_name"}}})
	})
	in := w.atPortal(op, map[string]any{"given_name": ""})
	o := w.read(w.as("", in, 201, "POST", "/portal/api/applications", `{"service":"simple"}`))
	id := o.str("application", "id")
	mine := "/portal/api/applications/" + id
	if o.get("form", "screens", 0, "elements", 2, "elements", 0, "fixed") != true || o.str("state", "faults", 0, "code") != "CLAIM" || !strings.Contains(o.str("state", "faults", 0, "message"), "Дахин нэвтэрч") {
		t.Fatalf("they are told to share it: %v", o)
	}
	w.as("", in, 400, "PATCH", mine, `{"values":{"born":"1970-01-01"}}`)
	w.as("", in, 400, "PATCH", mine, `{"values":{"called":"Somebody"}}`)
	w.as("", in, 200, "PATCH", mine, `{"values":{"number_of":1}}`)

	// A draft from before may have what was typed.
	if err := w.g.InTx(context.Background(), func(tx pgx.Tx) error {
		a, err := w.g.application(context.Background(), tx, id, forUpdate)
		if err != nil {
			return err
		}
		a.Values["born"] = "1970-01-01"
		return w.g.save(context.Background(), tx, a)
	}); err != nil {
		t.Fatal(err)
	}
	w.as("", in, 422, "POST", mine+"/send", `{"confirmed":true}`)

	// They sign in again and share it, and go on with the same draft.
	in = w.atPortal(op, map[string]any{"birthdate": "1990-05-17", "given_name": "Бат"})
	if o = w.read(w.as("", in, 200, "GET", mine, "")); o.get("state", "ready") != true || o.str("state", "values", "born") != "1990-05-17" {
		t.Fatalf("%v", o.get("state"))
	}
	w.as("", in, 400, "PATCH", mine, `{"values":{"born":"1970-01-01"}}`)
	w.as("", in, 200, "POST", mine+"/send", `{"confirmed":true}`)
	if o = w.person("front@example.mn", 200, "GET", "/v1/work/tasks/"+w.task("desk"), ""); o.str("values", "born") != "1990-05-17" || o.str("values", "called") != "Бат" {
		t.Fatalf("%v", o.get("values"))
	}

	// Another portal answers for its people itself.
	w.apply("b", `{"born":"1970-01-01"}`)
}

func TestTheExampleCanBeAppliedForWithoutAnEmailInTheSignIn(t *testing.T) {
	w := newWorld(t)
	op := w.provider()
	w.publish(nil)
	in := w.atPortal(op, map[string]any{"name": "Бат"})
	id := w.read(w.as("", in, 201, "POST", "/portal/api/applications", `{"service":"business"}`)).str("application", "id")
	if o := w.read(w.as("", in, 200, "PATCH", "/portal/api/applications/"+id, answered)); o.str("state", "values", "email") != "a@example.mn" {
		t.Fatalf("%v", o.get("state"))
	}
}

func TestAnAnswerIsOnlyOfWhatWasAsked(t *testing.T) {
	w := newWorld(t)
	slow, asked := make(chan bool), make(chan bool, 1)
	w.neighbour("registry", func(_ int, r *http.Request, _ string) (int, string) {
		if r.URL.Path == "/N-9" {
			asked <- true
			<-slow
		}
		return 200, `{"name":"owner of ` + r.URL.Path + `"}`
	})
	w.publish(func(s *Service) {
		simple(human("desk", theEnd))(s)
		// The number goes into a formula, and that into the question.
		s.Actions = []*Action{{ID: "ask", Name: Text{"": "Ask"}, Steps: []*Step{{Do: doCall, Connection: "registry", Method: "GET", Path: "/{code}", Save: []Pair{{"found", "answer.name"}, {"nick", "answer.name"}}}}}}
		s.Screens[0].Elements[0].Action = "ask"
		s.Screens[0].Elements[1].Required = true
		s.Screens[0].Elements = append(s.Screens[0].Elements, &Element{ID: "code", Type: "text", Label: Text{"": "Code"}, Formula: `CONCAT("N-", number_of)`},
			&Element{ID: "nick", Type: "text", Label: Text{"": "Nick"}}, &Element{ID: "other", Type: "text", Label: Text{"": "Other"}})
	})
	id := w.person("a", 201, "POST", "/v1/my/applications", `{"service":"simple"}`).str("application", "id")
	mine := "/v1/my/applications/" + id
	found := func(o object) string { return o.str("state", "values", "found") }
	if o := w.person("a", 200, "POST", mine+"/actions/number_of", `{"values":{"number_of":7}}`); found(o) != "owner of /N-7" {
		t.Fatalf("%v", o)
	}
	if o := w.person("a", 200, "PATCH", mine, `{"values":{"number_of":7,"other":"x"}}`); found(o) != "owner of /N-7" {
		t.Fatalf("nothing changed that it was asked with: %v", o)
	}
	if o := w.person("a", 200, "PATCH", mine, `{"values":{"number_of":8}}`); found(o) != "" || o.str("state", "values", "nick") != "owner of /N-7" {
		t.Fatalf("only what the applicant can correct stays: %v", o)
	}
	w.person("a", 422, "POST", mine+"/send", `{"confirmed":true}`)

	// It changes while the other system is thinking.
	done := make(chan *httptest.ResponseRecorder)
	go func() {
		req := httptest.NewRequest("POST", mine+"/actions/number_of", strings.NewReader(`{"values":{"number_of":9}}`))
		req.Header.Set("Authorization", "Bearer "+w.key)
		req.Header.Set(headerPerson, "a")
		rec := httptest.NewRecorder()
		w.Router.ServeHTTP(rec, req)
		done <- rec
	}()
	<-asked
	w.person("a", 200, "PATCH", mine, `{"values":{"number_of":10}}`)
	close(slow)
	if o := w.read(<-done); o.get("did") == nil || found(o) != "" {
		t.Fatalf("the answer comes too late: %v", o)
	}
}

func TestATableHasAnEnd(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		each(s.screenElements(), func(e *Element) {
			if e.ID == "owners" {
				e.Elements = append(e.Elements, &Element{ID: "part", Type: typeNumber, Label: Text{"": "Part"}, Formula: "row.share / SUM(owners.share)"})
			}
		})
	})
	rows := func(n int) string {
		return `{"values":{"owners":[` + strings.TrimSuffix(strings.Repeat(`{"share":1},`, n), ",") + `]}}`
	}
	id := w.draft("a")
	mine := "/v1/my/applications/" + id
	began := time.Now()
	w.person("a", 200, "PATCH", mine, rows(mostRows))
	t.Logf("%d rows with a formula over all of them took %s", mostRows, time.Since(began))
	if o := w.person("a", 400, "PATCH", mine, rows(mostRows+1)); o.str("code") != "TOO_MANY_ROWS" {
		t.Fatalf("%v", o)
	}

	// One that is longer from before can be read, and made shorter.
	if err := w.g.InTx(context.Background(), func(tx pgx.Tx) error {
		a, err := w.g.application(context.Background(), tx, id, forUpdate)
		if err != nil {
			return err
		}
		a.Values["owners"] = append(a.Values["owners"].([]any), map[string]any{}, map[string]any{})
		return w.g.save(context.Background(), tx, a)
	}); err != nil {
		t.Fatal(err)
	}
	w.person("a", 200, "PATCH", mine, rows(mostRows+1))
	w.person("a", 400, "PATCH", mine, rows(mostRows+2))
	w.person("a", 200, "PATCH", mine, answered)
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	w.person("front@example.mn", 400, "PATCH", "/v1/work/tasks/"+w.task("front"), rows(mostRows+1))
	w.do(400, "PUT", "/applications/"+id, `{"applicantId":"a","formData":{"data":`+strings.TrimSuffix(strings.TrimPrefix(rows(mostRows+1), `{"values":`), `}`)+`}}`)
}

func TestAPDFTakesThePlaceOfTheOneBefore(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		desk := human("desk", theEnd)
		desk.Elements = []*Element{{ID: "again", Type: typeButton, Label: Text{"": "Print"}, Action: "print"}}
		simple(desk)(s)
		page := func(id, text string) *Template {
			return &Template{ID: id, Name: Text{"": id}, Items: []*Item{{Type: "text", Text: Text{"": text}}}}
		}
		s.Templates = []*Template{page("one", "{number_of}"), page("two", "two")}
		s.Actions = []*Action{{ID: "print", Name: Text{"": "Print"}, Steps: []*Step{{Do: doPDF, Template: "one"}}}, {ID: "both", Name: Text{"": "Both"}, Steps: []*Step{{Do: doPDF, Template: "one"}, {Do: doPDF, Template: "two"}}}}
		s.Screens[0].Elements = append(s.Screens[0].Elements, &Element{ID: "print", Type: typeButton, Label: Text{"": "Print"}, Action: "print"},
			&Element{ID: "both", Type: typeButton, Label: Text{"": "Both"}, Action: "both"})
	})
	id := w.person("a", 201, "POST", "/v1/my/applications", `{"service":"simple"}`).str("application", "id")
	mine := "/v1/my/applications/" + id
	there := func(want int) {
		t.Helper()
		if o := w.person("a", 200, "GET", mine, ""); o.len("documents") != want {
			t.Fatalf("%d documents, want %d: %v", o.len("documents"), want, o.get("documents"))
		}
	}
	for _, step := range []struct {
		press string
		want  int
	}{{"print", 1}, {"print", 1}, {"both", 2}, {"print", 2}} {
		o := w.person("a", 200, "POST", mine+"/actions/"+step.press, `{}`)
		there(step.want)
		w.as(w.key, headers{headerPerson: "a"}, 200, "GET", mine+"/documents/"+o.str("did", "files", 0), "")
	}
	w.person("a", 200, "POST", mine+"/send", `{"confirmed":true}`)
	for range 2 {
		w.person("front@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("desk")+"/actions/again", `{}`)
		there(3) // the applicant's stay
	}
}

func TestOnePersonDoesNotKeepThePortalBusy(t *testing.T) {
	w := newWorld(t)
	op := w.provider()
	in := w.atPortal(op, map[string]any{})
	for range perMinute {
		w.as("", in, 200, "GET", "/portal/api/applications", "")
	}
	w.as("", in, 429, "GET", "/portal/api/applications", "")
	w.as("", w.atPortal(op, map[string]any{}), 429, "GET", "/portal/api/applications", "") // signed in again
	w.as("", nil, 200, "GET", "/portal/api/services", "")
	now := time.Now()
	if !w.g.paces.within("person-2", now) || w.g.paces.within("person-1", now) {
		t.Fatal("others go on")
	}
	if !w.g.paces.within("person-1", now.Add(time.Minute)) || len(w.g.paces.by) != 1 {
		t.Fatal("and after a minute so do they, and nobody else is remembered")
	}
}

func TestThePortalOfAnotherDoesNotSeeWhatTheOfficeKeeps(t *testing.T) {
	w := newWorld(t)
	w.people()
	t.Setenv(envAddress, "https://register.example.mn")
	w.publish(func(s *Service) {
		desk := human("desk", theEnd)
		simple(desk)(s)
		certified(s)
		desk.Gives, desk.Elements = []string{"paper"}, []*Element{{ID: "remark", Type: "text", Label: Text{"": "Remark"}}}
	})
	_, portal := w.Key(permApply)
	_, office := w.Key(permProcess)
	id := w.read(w.as(portal, nil, 200, "POST", "/services/simple/applications", `{"applicantId":"a","formData":{"data":{"number_of":3,"theirs":"x"}}}`)).str("fileId")
	task := "/v1/work/tasks/" + w.task("desk")
	w.person("front@example.mn", 200, "PATCH", task, `{"values":{"remark":"look closely"}}`)
	w.person("front@example.mn", 200, "POST", task+"/results/paper", "") // to look at it first
	see := func(key string) (object, []any) {
		t.Helper()
		data := object(w.read(w.as(key, nil, 200, "GET", "/applications/"+id, "")).get("applicationData").(map[string]any))
		return object(data.get("formData", "data").(map[string]any)), data.get("documentUrls").([]any)
	}
	values, links := see(office)
	if values.str("remark") != "look closely" || len(links) != 1 {
		t.Fatalf("the office sees all: %v %v", values, links)
	}
	paper := links[0].(string)
	w.as(office, nil, 200, "GET", paper, "")
	if values, links = see(portal); values.get("remark") != nil || values.get("number_of") != 3.0 || values.str("theirs") != "x" || len(links) != 0 {
		t.Fatalf("and the portal what is the applicant's: %v %v", values, links)
	}
	w.as(portal, nil, 404, "GET", paper, "")
	w.as(office, nil, 200, "PUT", "/applications/"+id, `{"applicantId":"a","formData":{"data":{"remark":"it is fine"}}}`)
	if mine := w.as(portal, headers{headerPerson: "a"}, 200, "GET", "/v1/my/applications/"+id, "").Body.String(); strings.Contains(mine, "look closely") || strings.Contains(mine, "fine") {
		t.Fatalf("nor what it was before: %s", mine)
	}
	w.approve("desk")
	if _, links = see(portal); len(links) != 1 {
		t.Fatal("it is handed over")
	}
	w.as(portal, nil, 200, "GET", links[0].(string), "")
}

func TestARoleThatCorrectsStaysWithItsRegistrations(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) { s.role("registrar").Edits = true })
	id := w.draft("a")
	w.person("a", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	front := "/v1/work/tasks/" + w.task("front")
	w.person("front@example.mn", 200, "POST", front+"/cash", `{"receipt":"R1"}`)
	w.person("front@example.mn", 200, "POST", front+"/decision", `{"decision":"approved"}`)
	registrar := "/v1/work/tasks/" + w.task("registrar")
	document := func(kind string) (out string) {
		t.Helper()
		if err := w.DB().QueryRow(context.Background(), `SELECT id FROM documents WHERE application_id = $1 AND document = $2`, id, kind).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// The lease and the health book are for the food permit, which is the inspector's.
	w.person("registrar@example.mn", 403, "POST", registrar+"/documents", upload("lease", "x.pdf", pdf))
	w.person("registrar@example.mn", 403, "DELETE", registrar+"/documents/"+document("lease"), "")
	w.person("registrar@example.mn", 404, "POST", registrar+"/originals/health", `{"seen":true}`)
	w.person("registrar@example.mn", 200, "POST", registrar+"/originals/charter", `{"seen":true}`)
	w.person("registrar@example.mn", 200, "POST", registrar+"/documents", upload("charter", "x.pdf", pdf))
	w.person("registrar@example.mn", 200, "DELETE", registrar+"/documents/"+document("charter"), "")
	w.person("inspector@example.mn", 200, "POST", "/v1/work/tasks/"+w.task("inspector")+"/originals/health", `{"seen":true}`)
}

func TestAnOperatorWhoIsNamedSeesTheApplicationsOfTheirGroups(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(nil)
	id := w.draft("a")
	w.person("a", 200, "POST", "/v1/my/applications/"+id+"/send", `{"confirmed":true}`)
	_, office := w.Key(permProcess)
	at := "/applications/" + id
	as := func(who string, status int, method, path, body string) object {
		t.Helper()
		return w.read(w.as(office, headers{headerPerson: who}, status, method, path, body))
	}
	change := func(name string) string {
		return `{"applicantId":"a","formData":{"data":{"` + name + `":"8800-1111"}}}`
	}
	for who, status := range map[string]int{"inspector@example.mn": 404, "nobody@example.mn": 404} {
		as(who, status, "GET", at, "")
	}
	as("nobody@example.mn", 403, "PUT", at, change("phone"))
	as("inspector@example.mn", 404, "PUT", at, change("phone"))
	if o := as("inspector@example.mn", 200, "GET", "/applications", ""); o.len("all") != 0 {
		t.Fatalf("%v", o)
	}
	if o := as("front@example.mn", 200, "GET", "/applications", ""); o.len("all") != 1 {
		t.Fatalf("%v", o)
	}
	as("front@example.mn", 200, "GET", at, "")
	as("front@example.mn", 200, "PUT", at, change("phone"))
	as("front@example.mn", 403, "PUT", at, change("clean")) // the inspector's own field

	front := "/v1/work/tasks/" + w.task("front")
	w.person("front@example.mn", 200, "POST", front+"/cash", `{"receipt":"R1"}`)
	w.person("front@example.mn", 200, "POST", front+"/decision", `{"decision":"approved"}`)
	as("front@example.mn", 200, "GET", at, "") // they had it
	as("front@example.mn", 403, "PUT", at, change("phone"))
	link := as("inspector@example.mn", 200, "GET", at, "").str("applicationData", "documentUrls", 0)
	as("inspector@example.mn", 200, "GET", link, "")
	as("inspector@example.mn", 403, "PUT", at, change("phone")) // their role does not correct
	w.as(office, nil, 200, "PUT", at, change("phone"))          // for nobody in particular
	w.as(office, nil, 200, "GET", at, "")

	// A key that also applies may name an applicant, and sees what is theirs.
	own := w.person("b", 200, "POST", "/documents", `{"file":"aGVsbG8="}`).str("url")
	w.publish(simple(human("desk", theEnd)))
	id = w.person("b", 200, "POST", "/services/simple/applications", `{"applicantId":"b","documentUrls":["`+own+`"]}`).str("fileId")
	w.person("b", 200, "GET", "/applications/"+id, "")
	w.person("b", 200, "GET", own, "")
}

func TestWhatWasRevokedStaysRevoked(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		first, second := human("first", "second"), human("second", theEnd)
		first.Gives, second.SentBack = []string{"paper"}, &Outcome{To: []string{"first"}}
		simple(first, second)(s)
		certified(s)
	})
	id := w.apply("a", `{}`)
	w.approve("first")
	d := w.results("a", id)[0]
	w.do(200, "POST", "/v1/applications/"+id+"/results/"+d.str("id")+"/revoke", "")
	w.sendBack("second")
	first := "/v1/work/tasks/" + w.task("first")
	if o := w.person("front@example.mn", 409, "POST", first+"/results/paper", ""); o.str("code") != "REVOKED" {
		t.Fatalf("%v", o)
	}
	w.person("front@example.mn", 409, "POST", first+"/documents", upload("paper", "paper.pdf", pdf))
	w.approve("first")
	w.approve("second")
	if got := w.state("a", id); got != stateApproved {
		t.Fatal(got)
	}
	if c := w.read(w.as("", nil, 200, "GET", "/v1/verify/"+d.str("code"), "")); c.str("state") != "revoked" {
		t.Fatalf("%v", c)
	}
}

func TestFiguresNameOfficialsToAdministratorsOnly(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.do(200, "PATCH", "/scim/v2/Groups/"+w.do(200, "GET", `/scim/v2/Groups?filter=displayName%20eq%20%22front-desk%22`, "").str("Resources", 0, "id"),
		`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"add","path":"members","value":[{"value":"`+w.do(200, "GET", `/scim/v2/Users?filter=userName%20eq%20%22inspector@example.mn%22`, "").str("Resources", 0, "id")+`"}]}]}`)
	w.publish(simple(human("desk", theEnd)))
	for _, who := range []string{"front@example.mn", "inspector@example.mn"} {
		w.apply("a", `{}`)
		w.person(who, 200, "POST", "/v1/work/tasks/"+w.task("desk")+"/decision", `{"decision":"approved"}`)
	}
	_, key := w.Key(permStatistics)
	rec := w.as(key, nil, 200, "GET", "/v1/statistics", "")
	if o := w.read(rec); o.len("roles") != 1 || o.get("roles", 0, "done") != 2.0 || strings.Contains(rec.Body.String(), "example.mn") {
		t.Fatalf("a key learns how many, and not whose: %v", o.get("roles"))
	}
	out, err := w.g.statistics(request{Request: httptest.NewRequest("GET", "/v1/statistics", nil), Admin: true})
	if err != nil || strings.Count(string(encode(out)), `"operator":"Op `) != 2 {
		t.Fatalf("%v %s", err, encode(out))
	}
}

func TestWhatIsUsedInManyPlacesIsWorkedOutOnce(t *testing.T) {
	w := newWorld(t)
	const deep = 40
	s := example(t, func(s *Service) {
		// Each determinant uses the next one twice, and from each role two ways lead to the next.
		roles := []*Role{}
		for i := range deep {
			next := fmt.Sprintf("next%d", i+1)
			if i == deep-1 {
				next = theEnd
			}
			first := human(fmt.Sprintf("next%d", i), fmt.Sprintf("left%d", i), fmt.Sprintf("right%d", i))
			first.Days = 1
			roles = append(roles, first, human(fmt.Sprintf("left%d", i), next), human(fmt.Sprintf("right%d", i), next))
		}
		simple(roles...)(s)
		for i := range deep {
			when := &Condition{Field: "number_of", Op: ">", Value: 1}
			if i < deep-1 {
				use := &Condition{Determinant: fmt.Sprintf("d%d", i+1)}
				when = &Condition{All: []*Condition{use, use}}
			}
			s.Determinants = append(s.Determinants, &Determinant{ID: fmt.Sprintf("d%d", i), Name: Text{"": "x"}, When: when})
		}
		s.Screens[0].Elements[1].When = &Condition{Determinant: "d0"}
	})
	for number, shown := range map[int]int{1: 1, 2: 2} {
		o := w.do(200, "POST", "/v1/preview", fmt.Sprintf(`{"service":%s,"values":{"number_of":%d}}`, encode(s), number))
		if o.len("state", "shown") != shown {
			t.Fatalf("with %d it shows %v", number, o.get("state", "shown"))
		}
	}
	w.publish(func(to *Service) { *to = *s })
	id := w.apply("a", `{"number_of":2}`)
	if n := w.count(`SELECT round(extract(epoch FROM due_at - sent_at) / 86400)::int FROM applications WHERE id = $1`, id); n != deep {
		t.Fatalf("it takes %d days, want %d", n, deep)
	}
}

func TestACertificateIsPrintedWithAnyLetters(t *testing.T) {
	w := newWorld(t)
	w.people()
	w.publish(func(s *Service) {
		simple(human("desk", theEnd))(s)
		certified(s)
		s.Screens[0].Elements = append(s.Screens[0].Elements, &Element{ID: "called", Type: "text", Label: Text{"": "Name"}}, &Element{ID: "code", Type: "text", Label: Text{"": "Code"}})
		s.Templates[0].Name = Text{"": "T 😀"}
		s.Templates[0].Items = append(s.Templates[0].Items, &Item{Type: "text", Text: Text{"": "{called}"}}, &Item{Type: "qr", Text: Text{"": "{code}"}})
	})
	for _, name := range []string{"Өлзий", "Бат 😀", "\U0010FFFF", "a\u2028b"} {
		id := w.apply("a", string(encode(map[string]string{"called": name, "code": name})))
		w.approve("desk")
		if len(w.results("a", id)) != 1 {
			t.Fatalf("%q", name)
		}
	}
	w.apply("a", string(encode(map[string]string{"code": strings.Repeat("x", 5000)})))
	if o := w.person("front@example.mn", 409, "POST", "/v1/work/tasks/"+w.task("desk")+"/decision", `{"decision":"approved"}`); o.str("code") != "QR_CODE" {
		t.Fatalf("the official is told why: %v", o)
	}
}
