package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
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
	g   *workflow
	key string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	t.Setenv("INTEGRATION_ALLOW_PRIVATE_TARGETS", "1")
	t.Setenv("ENVIRONMENT", "test")
	w := &world{t: t}
	w.Block = blocktest.New(t, options(), func(b *blocksdk.Block) { w.g = setup(b) })
	_, w.key = w.Key(permDesign, permRun, permTasks, permManage, permPeople)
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

// person does something with a task or a process as one of the people.
func (w *world) person(name string, status int, method, path, body string) object {
	w.t.Helper()
	return w.read(w.as(w.key, headers{headerPerson: name}, status, method, path, body))
}

// publish draws a process and turns it on.
func (w *world) publish(key, elements, arrows string, more func(*Model)) {
	w.t.Helper()
	m := drawn(w.t, elements, arrows, more)
	m.Key, m.Name = key, "The "+key
	if w.count(`SELECT count(*) FROM processes WHERE key = $1`, key) == 0 {
		w.do(201, "POST", "/v1/processes", string(encode(m)))
	} else {
		w.do(200, "PUT", "/v1/processes/"+key+"/draft", string(encode(m)))
	}
	w.do(200, "POST", "/v1/processes/"+key+"/publish", "")
}

func (w *world) start(key, values string) string {
	w.t.Helper()
	return w.do(201, "POST", "/processes/"+key+"/start", `{"processStartedBy":"bat","values":`+values+`}`).str("id")
}

func (w *world) work() {
	w.t.Helper()
	if err := w.g.work(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

// goOn does what is due, however late, and then what comes of it.
func (w *world) goOn() {
	w.t.Helper()
	w.work()
	w.exec(`UPDATE waits SET due_at = now() WHERE due_at IS NOT NULL`)
	w.exec(`UPDATE jobs SET due_at = now()`)
	w.work()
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

func (w *world) isAt(id, state string) object {
	w.t.Helper()
	o := w.do(200, "GET", "/v1/instances/"+id, "")
	if got := o.str("instance", "state"); got != state {
		w.t.Fatalf("the instance is %s and not %s: %v %v", got, state, o.get("instance", "error"), o.get("places"))
	}
	return o
}

func (w *world) onlyTask(process string) string {
	w.t.Helper()
	var id string
	if err := w.DB().QueryRow(context.Background(), `SELECT id FROM tasks WHERE process_key = $1 AND closed_at IS NULL`, process).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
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

func TestACallIsMadeOnceAndTriedAgain(t *testing.T) {
	w := newWorld(t)
	seen := make(chan string, 10)
	calls := w.neighbour("bank", func(n int, r *http.Request, body string) (int, string) {
		seen <- r.Method + " " + r.URL.String() + " " + r.Header.Get("Authorization") + " " + r.Header.Get("X-Case") + " " + r.Header.Get("Idempotency-Key") + " " + body
		if n < 3 {
			return 503, "down"
		}
		return 200, `{"paid":true,"sum":[1,2]}`
	})
	w.publish("pay", "startEvent:s serviceTask:call scriptTask:t endEvent:e", "s>call\ncall>t\nt>e", func(m *Model) {
		m.byID["call"].Call = &Call{Connection: "bank", Method: "POST", Path: "=`/pay/${id}?a=1`", Body: "({sum: amount})", Headers: []Value{{"X-Case", "'c' + id"}, {"Authorization", "'mine'"}}, Retries: 2}
		m.byID["call"].Outputs = []Value{{"answer", "response"}}
		script(m, "t", "vars.total = answer.body.sum[1] + answer.status")
	})
	id := w.start("pay", `{"id":7,"amount":12.5}`)
	w.work()
	w.isAt(id, "running")
	if calls.Load() != 1 || w.count(`SELECT count(*) FROM jobs WHERE due_at BETWEEN now() + interval '5 seconds' AND now() + interval '11 seconds' AND leased_until IS NULL`) != 1 {
		t.Errorf("%d calls were made before the first wait", calls.Load())
	}
	w.goOn()
	w.goOn()
	o := w.isAt(id, "completed")
	if o.get("instance", "values", "total") != 202.0 {
		t.Errorf("the values are %v", o.get("instance", "values"))
	}
	first, second := <-seen, <-seen
	parts := strings.Split(first, " ")
	if first != second || parts[0] != "POST" || parts[1] != "/pay/7?a=1" || parts[3] != "secret-key" || parts[4] != "c7" || len(parts[5]) != 36 || parts[6] != `{"sum":12.5}` {
		t.Errorf("the calls were %q and %q", first, second)
	}

	// What it is told is wrong is not tried again, and is put right by hand.
	calls = w.neighbour("bank", func(n int, _ *http.Request, body string) (int, string) {
		if strings.Contains(body, "12") {
			return 422, "the sum of Bat is too much"
		}
		return 200, `{"sum":[1,1]}`
	})
	id = w.start("pay", `{"id":7,"amount":12.5}`)
	w.work()
	o = w.isAt(id, "failed")
	if calls.Load() != 1 || o.str("instance", "error") != "HTTP_422: bank answered 422" || o.str("places", 0, "for") != "repair" || o.get("instance", "ended") != false {
		t.Errorf("it failed with %v at %v", o.get("instance"), o.get("places"))
	}
	w.do(400, "PUT", "/v1/instances/"+id+"/values", `{"values":{"a-b":1}}`)
	w.do(200, "PUT", "/v1/instances/"+id+"/values", `{"values":{"amount":5,"gone":null}}`)
	w.do(200, "POST", "/v1/instances/"+id+"/retry", `{}`)
	w.work()
	w.isAt(id, "completed")
	w.do(409, "POST", "/v1/instances/"+id+"/retry", `{}`)

	// Or it is gone past.
	w.do(204, "DELETE", "/v1/connections/bank", "")
	id = w.start("pay", `{"id":7,"amount":12.5}`)
	w.work()
	w.isAt(id, "failed")
	w.do(409, "POST", "/v1/instances/"+id+"/retry", `{"token":"zz"}`)
	w.do(200, "POST", "/v1/instances/"+id+"/retry", `{"skip":true}`)
	o = w.isAt(id, "failed") // the script has no answer to read
	w.do(200, "POST", "/v1/instances/"+id+"/retry", fmt.Sprintf(`{"skip":true,"token":%q}`, o.str("places", 0, "token")))
	w.isAt(id, "completed")
	// An address inside, and a path that is not one.
	w.do(400, "PUT", "/v1/connections/x", `{"url":"ftp://a.mn"}`)
	w.do(400, "PUT", "/v1/connections/x", `{"url":"https://user@a.mn"}`)
}

func TestACallThatFailsIsLoggedWithoutItsPath(t *testing.T) {
	w := newWorld(t)
	var log bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	w.do(200, "PUT", "/v1/connections/registry", `{"url":"http://127.0.0.1:1"}`)
	w.publish("ask", "startEvent:s serviceTask:c endEvent:e", "s>c\nc>e", func(m *Model) {
		m.byID["c"].Call = &Call{Connection: "registry", Method: "GET", Path: "=`/people/${number}`"}
	})
	w.start("ask", `{"number":"AA00112233"}`)
	w.work()
	if text := log.String(); strings.Contains(text, "AA00112233") || !strings.Contains(text, "a call failed") || !strings.Contains(text, "refused") {
		t.Errorf("the log is %s", text)
	}
}

func TestTheKeysOfAConnectionStayWithItsAddress(t *testing.T) {
	w := newWorld(t)
	w.do(200, "PUT", "/v1/connections/x", `{"url":"https://a.mn/api/","headers":{"X-Key":"sesame"}}`)
	w.do(200, "PUT", "/v1/connections/x", `{"url":"https://a.mn/v2","description":"d"}`)
	w.do(400, "PUT", "/v1/connections/x", `{"url":"https://b.mn/v2"}`)
	list := w.as(w.key, nil, 200, "GET", "/v1/connections", "").Body.String()
	if strings.Contains(list, "sesame") || !strings.Contains(list, `"X-Key"`) || !strings.Contains(list, "https://a.mn/v2") {
		t.Errorf("the list is %s", list)
	}
	var sealed []byte
	kept := map[string]string{}
	if err := w.g.DB().QueryRow(context.Background(), `SELECT headers FROM connections`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if err := w.g.Unseal(sealed, "connection:x", &kept); err != nil || kept["X-Key"] != "sesame" {
		t.Errorf("it is %v %v", kept, err)
	}
	if w.count(`SELECT count(*) FROM connections WHERE position('sesame'::bytea IN headers) > 0`) != 0 {
		t.Error("the key is kept as it is")
	}
	t.Setenv("ENVIRONMENT", "")
	w.do(400, "PUT", "/v1/connections/x", `{"url":"http://a.mn/v2","headers":{}}`)
}

func TestTwoWhoMakeAConnectionAtOnceDoNotShareItsKeys(t *testing.T) {
	t.Setenv("BLOCK_RATE_PER_MINUTE", "100000")
	w := newWorld(t)
	for i := range 60 {
		name := fmt.Sprintf("bank%d", i)
		var wg sync.WaitGroup
		for _, body := range []string{`{"url":"https://a.mn","headers":{"X-Key":"sesame"}}`, `{"url":"https://b.mn"}`} {
			wg.Go(func() {
				req := httptest.NewRequest("PUT", "/v1/connections/"+name, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+w.key)
				w.Router.ServeHTTP(httptest.NewRecorder(), req)
			})
		}
		wg.Wait()
		var address string
		var sealed []byte
		if err := w.DB().QueryRow(context.Background(), `SELECT url, headers FROM connections WHERE name = $1`, name).Scan(&address, &sealed); err != nil {
			t.Fatal(err)
		}
		kept := map[string]string{}
		if err := w.g.Unseal(sealed, "connection:"+name, &kept); err != nil || address != "https://a.mn" || kept["X-Key"] != "sesame" {
			t.Fatalf("%s is for %s with %v %v", name, address, kept, err)
		}
	}
}

func TestTasksAreForWhoeverIsInTheGroup(t *testing.T) {
	w := newWorld(t)
	people := map[string]string{}
	for _, name := range []string{"bat", "saraa", "dorj"} {
		people[name] = w.do(201, "POST", "/scim/v2/Users", fmt.Sprintf(`{"userName":%q}`, name)).str("id")
	}
	w.do(201, "POST", "/scim/v2/Groups", fmt.Sprintf(`{"displayName":"clerks","members":[{"value":%q},{"value":%q}]}`, people["bat"], people["saraa"]))
	w.publish("permit", "startEvent:s userTask:look exclusiveGateway:x endEvent:e userTask:sign endEvent:e2", "s>look\nlook>x\nx>e ok\nx>sign\nsign>e2", func(m *Model) {
		m.byID["x"].Default = "f3"
		m.byID["s"].Fields = []Field{{Name: "owner", Type: "text", Required: true}, {Name: "area", Type: "number"}}
		m.byID["look"].Task = &Task{Groups: []string{"clerks"}, Due: "P3D"}
		m.byID["look"].Inputs = []Value{{"asked", "owner + ' wants ' + area"}}
		m.byID["look"].Fields = []Field{{Name: "ok", Type: "yes-no", Required: true}, {Name: "area", Type: "number"}, {Name: "how", Type: "choice", Options: []string{"fast", "slow"}}}
		m.byID["sign"].Task = &Task{Assignee: "=vars.boss || 'dorj'"}
	})
	w.do(400, "POST", "/processes/permit/start", `{"processStartedBy":"x"}`)
	id := w.start("permit", `{"owner":"Tuya","area":"12.5"}`)
	if n := w.person("dorj", 200, "GET", "/v1/tasks", "").len("tasks"); n != 0 {
		t.Errorf("somebody else sees %d tasks", n)
	}
	w.person("nobody", 403, "GET", "/v1/tasks", "")
	w.do(400, "GET", "/v1/tasks", "")
	list := w.person("BAT", 200, "GET", "/v1/tasks?process=permit", "")
	task := "/v1/tasks/" + list.str("tasks", 0, "id")
	if due, err := time.Parse(time.RFC3339, list.str("tasks", 0, "dueAt")); err != nil || time.Until(due) < 71*time.Hour {
		t.Errorf("it is due %v", due)
	}
	whole := w.person("bat", 200, "GET", task, "")
	if whole.get("values", "area") != 12.5 || whole.str("shows", "asked") != "Tuya wants 12.5" || whole.len("fields") != 3 {
		t.Errorf("the task is %v", whole)
	}
	w.person("dorj", 404, "GET", task, "")
	w.person("dorj", 404, "POST", task+"/complete", `{"values":{"ok":true}}`)
	w.person("bat", 200, "POST", task+"/claim", "")
	w.person("saraa", 404, "GET", task, "")
	w.person("bat", 200, "POST", task+"/release", "")
	w.person("saraa", 200, "POST", task+"/claim", "")
	for _, body := range []string{`{}`, `{"values":{"ok":"maybe"}}`, `{"values":{"ok":true,"how":"never"}}`, `{"values":{"ok":true,"more":1}}`} {
		w.person("saraa", 400, "POST", task+"/complete", body)
	}
	w.do(200, "POST", "/v1/instances/"+id+"/suspend", "")
	w.person("saraa", 409, "POST", task+"/complete", `{"values":{"ok":false}}`)
	if w.do(200, "GET", "/instances/"+id, "").str("state") != "suspended" {
		t.Error("it is not suspended")
	}
	w.do(200, "POST", "/v1/instances/"+id+"/resume", "")
	done := w.person("saraa", 200, "POST", task+"/complete", `{"values":{"ok":false,"how":"slow"}}`)
	if done.str("closedBy") != "saraa" || done.str("outcome") != "done" {
		t.Errorf("the task is %v", done)
	}
	w.person("saraa", 409, "POST", task+"/complete", `{"values":{"ok":false}}`)
	o := w.isAt(id, "running")
	if o.get("instance", "values", "how") != "slow" || o.get("instance", "values", "area") != 12.5 || o.str("places", 0, "element") != "sign" {
		t.Errorf("the instance is %v", o)
	}
	sign := "/v1/tasks/" + w.onlyTask("permit")
	w.person("dorj", 409, "POST", sign+"/release", "")
	w.person("dorj", 200, "POST", sign+"/complete", `{}`)
	w.isAt(id, "completed")
	if n := w.person("saraa", 200, "GET", "/v1/tasks?closed=true", "").len("tasks"); n != 1 {
		t.Errorf("saraa has closed %d", n)
	}

	// Whoever may start it.
	w.do(200, "PUT", "/v1/processes/permit", `{"enabled":true,"starters":["clerks"],"keepDays":0}`)
	w.person("dorj", 403, "POST", "/processes/permit/start", `{"values":{"owner":"a"}}`)
	w.person("bat", 201, "POST", "/processes/permit/start", `{"values":{"owner":"a"}}`)
	w.do(201, "POST", "/processes/permit/start", `{"processStartedBy":"bat","values":{"owner":"a"}}`)
	w.do(200, "PATCH", "/scim/v2/Users/"+people["bat"], `{"Operations":[{"op":"replace","path":"active","value":false}]}`)
	w.person("bat", 403, "POST", "/processes/permit/start", `{"values":{"owner":"a"}}`)
}

func TestMessagesFindTheirInstance(t *testing.T) {
	w := newWorld(t)
	w.publish("order", "startEvent:s sendTask:ask receiveTask:hear endEvent:e", "s>ask\nask>hear\nhear>e", func(m *Model) {
		m.byID["ask"].Event, m.byID["ask"].Inputs = &Event{Kind: kindMessage, Name: "order", Key: "number"}, []Value{{"number", "number"}, {"wants", "'bread'"}}
		m.byID["hear"].Event = &Event{Kind: kindMessage, Name: "sent", Key: "number"}
		m.byID["hear"].Outputs = []Value{{"parcel", "message.parcel"}}
	})
	w.publish("shop", "startEvent:got task:pack endEvent:done", "got>pack\npack>done", func(m *Model) {
		m.byID["got"].Event = &Event{Kind: kindMessage, Name: "order"}
		m.byID["done"].Event, m.byID["done"].Inputs = &Event{Kind: kindMessage, Name: "sent", Key: "number"}, []Value{{"parcel", "wants + ' for ' + number"}}
	})
	one, two := w.start("order", `{"number":1}`), w.start("order", `{"number":2}`)
	w.work()
	for id, want := range map[string]string{one: "bread for 1", two: "bread for 2"} {
		if got := w.isAt(id, "completed").get("instance", "values", "parcel"); got != want {
			t.Errorf("it got %v and not %s", got, want)
		}
	}
	w.do(409, "POST", "/processes/shop/start", `{"processStartedBy":"x"}`)

	// From outside, before anybody waits and after.
	w.do(404, "POST", "/v1/messages", `{"name":"sent","key":"9"}`)
	w.do(202, "POST", "/v1/messages", `{"name":"sent","key":"9","values":{"parcel":"early"},"keepSeconds":60}`)
	w.do(200, "PUT", "/v1/processes/shop", `{"enabled":false}`)
	id := w.start("order", `{"number":9}`)
	if got := w.isAt(id, "completed").get("instance", "values", "parcel"); got != "early" {
		t.Errorf("it got %v", got)
	}
	id = w.start("order", `{"number":"A"}`)
	w.work()
	w.do(200, "POST", "/v1/instances/"+id+"/suspend", "")
	w.do(404, "POST", "/v1/messages", `{"name":"sent","key":"A"}`)
	w.do(200, "POST", "/v1/instances/"+id+"/resume", "")
	if took := w.do(202, "POST", "/v1/messages", `{"name":"sent","key":"A","values":{}}`); took.str("instance") != id {
		t.Errorf("it was taken by %v", took)
	}
	w.isAt(id, "completed")
	if w.count(`SELECT count(*) FROM waits`) != 0 {
		t.Error("something waits still")
	}
}

func TestAMessageAndItsWaitDoNotMiss(t *testing.T) {
	w := newWorld(t)
	w.publish("p", "startEvent:s receiveTask:hear endEvent:e", "s>hear\nhear>e", func(m *Model) {
		m.byID["hear"].Event = &Event{Kind: kindMessage, Name: "m", Key: "k"}
	})
	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() {
			req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(fmt.Sprintf(`{"name":"m","key":"%d","keepSeconds":60}`, i)))
			req.Header.Set("Authorization", "Bearer "+w.key)
			w.Router.ServeHTTP(httptest.NewRecorder(), req)
		})
		all.Go(func() {
			req := httptest.NewRequest("POST", "/processes/p/start", strings.NewReader(fmt.Sprintf(`{"processStartedBy":"x","values":{"k":%d}}`, i)))
			req.Header.Set("Authorization", "Bearer "+w.key)
			w.Router.ServeHTTP(httptest.NewRecorder(), req)
		})
	}
	all.Wait()
	if done, left := w.count(`SELECT count(*) FROM instances WHERE state = 'completed'`), w.count(`SELECT count(*) FROM messages`); done != 20 || left != 0 {
		t.Errorf("%d of 20 got theirs, and %d messages are left", done, left)
	}
}

func TestSignalsReachEverybody(t *testing.T) {
	w := newWorld(t)
	w.publish("waits", "startEvent:s intermediateCatchEvent:c endEvent:e", "s>c\nc>e", func(m *Model) {
		m.byID["c"].Event = &Event{Kind: kindSignal, Name: "flood"}
		m.byID["c"].Outputs = []Value{{"where", "message.where"}}
	})
	w.publish("begins", "startEvent:s endEvent:e", "s>e", func(m *Model) { m.byID["s"].Event = &Event{Kind: kindSignal, Name: "flood"} })
	w.publish("tells", "startEvent:s intermediateThrowEvent:t endEvent:e", "s>t\nt>e", func(m *Model) {
		m.byID["t"].Event, m.byID["t"].Inputs = &Event{Kind: kindSignal, Name: "flood"}, []Value{{"where", "'north'"}}
	})
	a, b := w.start("waits", `{}`), w.start("waits", `{}`)
	w.start("tells", `{}`)
	w.work()
	for _, id := range []string{a, b} {
		if got := w.isAt(id, "completed").get("instance", "values", "where"); got != "north" {
			t.Errorf("it heard %v", got)
		}
	}
	if n := w.do(202, "POST", "/v1/signals", `{"name":"flood"}`).get("instances"); n != 1.0 {
		t.Errorf("the signal reached %v", n)
	}
	if n := w.count(`SELECT count(*) FROM instances WHERE process_key = 'begins' AND state = 'completed'`); n != 2 {
		t.Errorf("%d began", n)
	}
}

func TestAProcessCallsAnother(t *testing.T) {
	w := newWorld(t)
	w.publish("child", "startEvent:s userTask:u exclusiveGateway:x endEvent:e endEvent:bad", "s>u\nu>x\nx>e ok\nx>bad", func(m *Model) {
		m.byID["x"].Default = "f3"
		m.byID["u"].Fields = []Field{{Name: "ok", Type: "yes-no"}}
		m.byID["bad"].Event = &Event{Kind: kindError, Name: "NO"}
		m.byID["s"].Fields = []Field{{Name: "n", Type: "number", Required: true}}
	})
	w.publish("parent", "startEvent:s callActivity:c endEvent:e boundaryEvent:b endEvent:e2", "s>c\nc>e\nb>e2", func(m *Model) {
		m.byID["c"].Calls, m.byID["c"].Inputs, m.byID["c"].Outputs = "child", []Value{{"n", "size"}}, []Value{{"got", "result.ok"}}
		m.byID["b"].AttachedTo, m.byID["b"].Event, m.byID["b"].Outputs = "c", &Event{Kind: kindError, Name: "NO"}, []Value{{"got", "error.code"}}
	})
	admin := func(name string) { w.do(201, "POST", "/scim/v2/Users", `{"userName":"`+name+`"}`) }
	admin("bat")
	for answer, want := range map[string]any{"true": true, "false": "NO"} {
		id := w.start("parent", `{"size":3}`)
		w.work()
		if children := w.isAt(id, "running").len("children"); children != 1 {
			t.Fatalf("it has %d children", children)
		}
		w.person("bat", 200, "POST", "/v1/tasks/"+w.onlyTask("child")+"/complete", `{"values":{"ok":`+answer+`}}`)
		w.work()
		if got := w.isAt(id, "completed").get("instance", "values", "got"); got != want {
			t.Errorf("%s gave %v", answer, got)
		}
	}
	// What the child needs is not there; then the parent is stopped with it.
	id := w.start("parent", `{"size":"many"}`)
	w.work()
	if got := w.isAt(id, "failed").str("instance", "error"); !strings.Contains(got, "VALUES") {
		t.Errorf("it failed with %s", got)
	}
	id = w.start("parent", `{"size":3}`)
	w.work()
	w.do(201, "POST", "/instances/"+id+"/stop", "")
	w.work()
	if n := w.count(`SELECT count(*) FROM instances WHERE ended_at IS NULL AND process_key = 'child'`); n != 0 {
		t.Errorf("%d children run on", n)
	}
	if n := w.count(`SELECT count(*) FROM tasks WHERE closed_at IS NULL`) + w.count(`SELECT count(*) FROM jobs`); n != 0 {
		t.Errorf("%d tasks and jobs are left", n)
	}
	w.do(409, "POST", "/instances/"+id+"/stop", "")
	// A child that is stopped by hand is an error of the parent.
	id = w.start("parent", `{"size":3}`)
	w.work()
	child := w.isAt(id, "running").str("children", 0, "id")
	w.do(201, "POST", "/instances/"+child+"/stop", "")
	w.work()
	if got := w.isAt(id, "failed").str("instance", "error"); !strings.Contains(got, "STOPPED") {
		t.Errorf("it failed with %s", got)
	}
}

func TestProcessesThatStartEachOtherEnd(t *testing.T) {
	w := newWorld(t)
	w.publish("round", "startEvent:s callActivity:c endEvent:e", "s>c\nc>e", func(m *Model) { m.byID["c"].Calls = "round" })
	id := w.start("round", `{}`)
	w.work()
	w.isAt(id, "running") // the deepest one is stuck, and is what somebody has to look at
	if n, stuck := w.count(`SELECT count(*) FROM instances`), w.count(`SELECT count(*) FROM instances WHERE state = 'failed'`); n != maxDepth+1 || stuck != 1 {
		t.Errorf("there are %d, and %d are stuck", n, stuck)
	}
}

func TestProcessesThatStartEachOtherByNameEnd(t *testing.T) {
	for _, kind := range []string{kindSignal, kindMessage} {
		t.Run(kind, func(t *testing.T) {
			w := newWorld(t)
			w.publish("echo", "startEvent:s intermediateCatchEvent:c endEvent:e", "s>c\nc>e", func(m *Model) {
				m.byID["s"].Event, m.byID["e"].Event = &Event{Kind: kind, Name: "again"}, &Event{Kind: kind, Name: "again"}
				m.byID["c"].Event = &Event{Kind: kindTimer, At: "2020-01-01"} // is over at once
			})
			w.do(400, "POST", "/v1/"+kind+"s", `{"name":"again","depth":-1000}`)
			w.do(202, "POST", "/v1/"+kind+"s", `{"name":"again"}`)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := w.g.work(ctx); err != nil {
				t.Error(err)
			}
			if n, jobs := w.count(`SELECT count(*) FROM instances WHERE state = 'completed'`), w.count(`SELECT count(*) FROM jobs`); n != maxDepth+1 || jobs != 0 {
				t.Fatalf("there are %d, and %d jobs", n, jobs)
			}
			// One that comes round every day is not without end in this way.
			w.publish("echo", "startEvent:s intermediateCatchEvent:c endEvent:e", "s>c\nc>e", func(m *Model) {
				m.byID["s"].Event, m.byID["e"].Event = &Event{Kind: kind, Name: "again"}, &Event{Kind: kind, Name: "again"}
				m.byID["c"].Event = &Event{Kind: kindTimer, After: "P1D"}
			})
			w.do(202, "POST", "/v1/"+kind+"s", `{"name":"again"}`)
			w.exec(`UPDATE instances SET depth = $1, created_at = now() - interval '1 day' WHERE ended_at IS NULL`, maxDepth)
			w.goOn()
			if n := w.count(`SELECT count(*) FROM instances WHERE ended_at IS NULL AND depth = 0`); n != 1 {
				t.Errorf("%d began the next day", n)
			}
		})
	}
}

func TestTriggers(t *testing.T) {
	w := newWorld(t)
	plain := func(key string, more func(*Model)) { w.publish(key, "startEvent:s endEvent:e", "s>e", more) }
	plain("night", nil)
	plain("second", nil)
	plain("alarm", nil)
	plain("bad", func(m *Model) { m.byID["e"].Event = &Event{Kind: kindError, Name: "X"} })
	started := func(key string) int { return w.count(`SELECT count(*) FROM instances WHERE process_key = $1`, key) }

	id := w.do(201, "POST", "/v1/triggers", `{"process":"night","every":"0 2 * * *","values":[{"name":"at","value":"now"},{"name":"n","value":"1 + 1"}]}`).str("id")
	w.work()
	if started("night") != 0 {
		t.Error("it began before its time")
	}
	w.exec(`UPDATE triggers SET next_at = now() - interval '3 days'`)
	w.work()
	if n := started("night"); n != 1 || w.count(`SELECT count(*) FROM triggers WHERE next_at > now() AND last_at IS NOT NULL`) != 1 {
		t.Errorf("after three days it began %d times: %v", n, w.do(200, "GET", "/v1/triggers", ""))
	}
	w.do(201, "POST", "/v1/triggers", `{"process":"second","after":"night","on":"completed","values":[{"name":"n","value":"n * 2"}]}`)
	w.do(201, "POST", "/v1/triggers", `{"process":"alarm","after":"bad","on":"failed","values":[{"name":"what","value":"instance.state"}]}`)
	w.do(201, "POST", "/v1/triggers", `{"process":"alarm","after":"night","on":"failed"}`)
	w.start("night", `{"n":4}`)
	w.start("bad", `{}`)
	w.work()
	if started("second") != 1 || started("alarm") != 1 {
		t.Errorf("after them began %d and %d", started("second"), started("alarm"))
	}
	var second string
	_ = w.DB().QueryRow(context.Background(), `SELECT id FROM instances WHERE process_key = 'second'`).Scan(&second)
	if got := w.isAt(second, "completed").get("instance", "values", "n"); got != 8.0 {
		t.Errorf("it was given %v", got)
	}

	// What is wrong with a start is noted, and the next one comes all the same.
	w.do(200, "PUT", "/v1/triggers/"+id, `{"process":"night","every":"R2/PT1H","values":[{"name":"n","value":"nothing.here"}]}`)
	for range 3 {
		w.exec(`UPDATE triggers SET next_at = now() WHERE next_at IS NOT NULL`)
		w.work()
	}
	if started("night") != 2 || w.count(`SELECT count(*) FROM triggers WHERE id = $1 AND next_at IS NULL AND last_error LIKE '%not defined%'`, id) != 1 {
		t.Errorf("the trigger is %v", w.do(200, "GET", "/v1/triggers", ""))
	}
	for _, body := range []string{`{"process":"night"}`, `{"process":"night","at":"2020-01-01"}`, `{"process":"no","at":"2099-01-01"}`, `{"process":"night","after":"no","on":"both"}`,
		`{"process":"night","after":"bad"}`, `{"process":"night","every":"R/PT1S"}`, `{"process":"night","every":"R/PT1H","after":"bad"}`, `{"process":"night","at":"2099-01-01","values":[{"name":"a","value":"("}]}`} {
		w.do(400, "POST", "/v1/triggers", body)
	}
	w.do(204, "DELETE", "/v1/triggers/"+id, "")

	// Those of a diagram go and come with it.
	plain("clock", func(m *Model) { m.byID["s"].Event = &Event{Kind: kindTimer, Every: "R/PT1H"} })
	plain("clock", func(m *Model) { m.byID["s"].Event = &Event{Kind: kindTimer, Every: "R/PT2H"} })
	if n := w.count(`SELECT count(*) FROM triggers WHERE process_key = 'clock' AND next_at > now() + interval '1 hour 59 minutes'`); n != 1 {
		t.Errorf("the clock has %d triggers", n)
	}
	w.do(200, "PUT", "/v1/processes/clock", `{"enabled":false}`)
	w.exec(`UPDATE triggers SET next_at = now() - interval '1 day' WHERE process_key = 'clock'`)
	w.work()
	w.do(200, "PUT", "/v1/processes/clock", `{"enabled":true}`)
	w.work()
	if started("clock") != 0 {
		t.Error("what was missed while it was off was made up for")
	}
}

func TestTimersAreOnTimeAndOnce(t *testing.T) {
	w := newWorld(t)
	w.publish("slow", "startEvent:s intermediateCatchEvent:c scriptTask:t endEvent:e", "s>c\nc>t\nt>e", func(m *Model) {
		m.byID["c"].Event = &Event{Kind: kindTimer, After: "=hours + 'x' && `PT${hours}H`"}
		script(m, "t", "vars.n = (vars.n || 0) + 1")
	})
	ids := []string{}
	for range 30 {
		ids = append(ids, w.start("slow", `{"hours":2}`))
	}
	w.work()
	if n := w.count(`SELECT count(*) FROM waits WHERE due_at BETWEEN now() + interval '119 minutes' AND now() + interval '2 hours'`); n != 30 {
		t.Fatalf("%d wait", n)
	}
	w.do(200, "POST", "/v1/instances/"+ids[0]+"/suspend", "")
	w.exec(`UPDATE waits SET due_at = now()`)
	var all sync.WaitGroup
	for range 6 {
		all.Go(func() {
			if err := w.g.work(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	w.isAt(ids[0], "suspended")
	for _, id := range ids[1:] {
		if n := w.isAt(id, "completed").get("instance", "values", "n"); n != 1.0 {
			t.Errorf("it was done %v times", n)
		}
	}
}

func TestADateThatIsTooFarAwayStopsOnlyItsInstance(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/scim/v2/Users", `{"userName":"bat"}`)
	w.publish("ask", "startEvent:s intermediateCatchEvent:c userTask:look endEvent:e", "s>c\nc>look\nlook>e", func(m *Model) {
		m.byID["c"].Event = &Event{Kind: kindTimer, After: "PT1S"}
		m.byID["look"].Task = &Task{Due: "=until"}
	})
	far, elsewhere := w.start("ask", `{"until":"P9999Y"}`), w.start("ask", `{"until":"9999-12-31T23:59:59-08:00"}`)
	near := w.start("ask", `{"until":"P3D"}`)
	w.goOn()
	for _, id := range []string{far, elsewhere} {
		if o := w.isAt(id, "failed"); !strings.HasPrefix(o.str("instance", "error"), "TIMER") {
			t.Errorf("it failed with %v", o.get("instance", "error"))
		}
	}
	w.isAt(near, "running")
	if o := w.person("bat", 200, "GET", "/v1/tasks", ""); o.len("tasks") != 1 {
		t.Errorf("the tasks are %v", o)
	}
}

func TestWhatPanicsDoesNotKeepTheOthersWaiting(t *testing.T) {
	w := newWorld(t)
	calls := w.neighbour("bank", func(int, *http.Request, string) (int, string) { return 200, `{}` })
	after := func(m *Model) { m.byID["c"].Event = &Event{Kind: kindTimer, After: "PT1H"} }
	call := func(m *Model) { m.byID["c"].Call = &Call{Connection: "bank", Method: "GET", Path: "/"} }
	clock := func(m *Model) { m.byID["s"].Event = &Event{Kind: kindTimer, Every: "R/PT1H"} }
	for _, key := range []string{"bad", "good"} {
		w.publish(key+"-timer", "startEvent:s intermediateCatchEvent:c task:t endEvent:e", "s>c\nc>t\nt>e", after)
		w.publish(key+"-call", "startEvent:s serviceTask:c task:t endEvent:e", "s>c\nc>t\nt>e", call)
		w.publish(key+"-clock", "startEvent:s task:t endEvent:e", "s>t\nt>e", clock)
		w.start(key+"-timer", `{}`)
		w.start(key+"-call", `{}`)
		if key == "bad" { // an event of no kind, which no check would let through
			for _, kind := range []string{"-timer", "-call", "-clock"} {
				v, err := w.g.latest(context.Background(), w.DB(), key+kind)
				if err != nil {
					t.Fatal(err)
				}
				v.Model.byID["t"].Type = "intermediateCatchEvent"
			}
		}
	}
	w.exec(`UPDATE waits SET due_at = now() - CASE WHEN process_key LIKE 'bad%' THEN interval '2 hours' ELSE interval '1 hour' END FROM instances i WHERE i.id = instance_id`)
	w.exec(`UPDATE triggers SET next_at = now() - CASE WHEN process_key LIKE 'bad%' THEN interval '2 hours' ELSE interval '1 hour' END`)
	w.work()
	if n := w.count(`SELECT count(*) FROM instances WHERE process_key LIKE 'good%' AND state = 'completed'`); n != 3 {
		t.Errorf("%d of 3 went on", n)
	}
	// Those that panicked are tried again later.
	if n := w.count(`SELECT count(*) FROM waits WHERE due_at > now()`) + w.count(`SELECT count(*) FROM jobs WHERE due_at > now() AND leased_until IS NULL`) +
		w.count(`SELECT count(*) FROM triggers WHERE process_key = 'bad-clock' AND next_at > now() AND last_error <> ''`); n != 3 || calls.Load() != 2 {
		t.Errorf("%d of 3 wait for later, after %d calls", n, calls.Load())
	}
}

func TestAnswersAtOnce(t *testing.T) {
	w := newWorld(t)
	w.publish("quick", "startEvent:s intermediateThrowEvent:x callActivity:c endEvent:e", "s>x\nx>c\nc>e", func(m *Model) {
		m.byID["c"].Calls, m.byID["c"].Outputs = "inner", []Value{{"sum", "result.sum"}}
	})
	w.publish("inner", "startEvent:s scriptTask:t endEvent:e", "s>t\nt>e", func(m *Model) { script(m, "t", "vars.sum = 3") })
	w.publish("long", "startEvent:s userTask:u endEvent:e", "s>u\nu>e", nil)
	ctx, stop := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		defer close(over)
		for ctx.Err() == nil {
			_ = w.g.work(ctx)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	defer func() { stop(); <-over }()
	if o := w.do(200, "POST", "/processes/quick/start?wait=20", `{"processStartedBy":"x"}`); o.get("values", "sum") != 3.0 || o.get("ended") != true {
		t.Errorf("it answered %v", o)
	}
	if o := w.do(202, "POST", "/processes/long/start?wait=1", `{"processStartedBy":"x"}`); o.str("state") != "running" {
		t.Errorf("it answered %v", o)
	}
	w.do(400, "POST", "/processes/long/start?wait=100", `{"processStartedBy":"x"}`)
}

func TestAStartThatIsRepeatedStartsOnce(t *testing.T) {
	w := newWorld(t)
	w.publish("p", "startEvent:s userTask:u endEvent:e", "s>u\nu>e", nil)
	_, other := w.Key(permRun)
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() {
			w.as(w.key, headers{"Idempotency-Key": "order 7"}, 201, "POST", "/processes/p/start", `{"processStartedBy":"x"}`)
		})
	}
	all.Wait()
	w.as(other, headers{"Idempotency-Key": "order 7"}, 201, "POST", "/processes/p/start", `{"processStartedBy":"x"}`)
	if n := w.count(`SELECT count(*) FROM instances`); n != 2 {
		t.Errorf("there are %d instances", n)
	}
}

func TestAnInstanceKeepsItsVersion(t *testing.T) {
	w := newWorld(t)
	w.do(201, "POST", "/scim/v2/Users", `{"userName":"bat"}`)
	draw := func(text string) {
		w.publish("p", "startEvent:s userTask:u scriptTask:t endEvent:e", "s>u\nu>t\nt>e", func(m *Model) { script(m, "t", "vars.by = '"+text+"'") })
	}
	draw("one")
	id := w.start("p", `{}`)
	draw("two")
	w.person("bat", 200, "POST", "/v1/tasks/"+w.onlyTask("p")+"/complete", `{}`)
	if by := w.isAt(id, "completed").get("instance", "values", "by"); by != "one" {
		t.Errorf("it was finished by %v", by)
	}
	if v := w.do(200, "GET", "/instances/"+w.start("p", `{}`), "").get("version"); v != 2.0 {
		t.Errorf("a new one is of %v", v)
	}
	w.do(409, "DELETE", "/v1/processes/p", "")
	w.exec(`UPDATE instances SET ended_at = now() - interval '40 days' WHERE id = $1`, id)
	w.do(200, "PUT", "/v1/processes/p", `{"enabled":true,"keepDays":30}`)
	if err := w.g.clean(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.do(404, "GET", "/instances/"+id, "")
	if w.count(`SELECT count(*) FROM log WHERE instance_id = $1`, id) == 0 {
		t.Error("the log went with the instance")
	}
}

func TestNothingPersonalIsKeptAsItIs(t *testing.T) {
	w := newWorld(t)
	w.publish("p", "startEvent:s userTask:u receiveTask:r endEvent:e", "s>u\nu>r\nr>e", func(m *Model) {
		m.byID["r"].Event = &Event{Kind: kindMessage, Name: "m", Key: "who"}
	})
	w.do(201, "POST", "/scim/v2/Users", `{"userName":"bat","displayName":"Zandanshatar","emails":[{"value":"zandanshatar@example.mn"}]}`)
	w.start("p", `{"who":"Zandanshatar"}`)
	w.do(202, "POST", "/v1/messages", `{"name":"other","key":"Zandanshatar","values":{"a":"Zandanshatar"},"keepSeconds":60}`)
	w.person("bat", 200, "POST", "/v1/tasks/"+w.onlyTask("p")+"/complete", `{}`)
	rows, err := w.DB().Query(context.Background(), `SELECT table_name FROM information_schema.tables WHERE table_schema = current_schema()`)
	if err != nil {
		t.Fatal(err)
	}
	tables := []string{}
	for rows.Next() {
		var name string
		_ = rows.Scan(&name)
		tables = append(tables, name)
	}
	if len(tables) < 14 {
		t.Fatalf("there are only %v", tables)
	}
	for _, name := range tables {
		if n := w.count(`SELECT count(*) FROM "` + name + `" t WHERE t::text ILIKE '%zandanshatar%' OR t::text ILIKE '%` + fmt.Sprintf("%x", "andanshatar") + `%'`); n != 0 {
			t.Errorf("%s has the name %d times", name, n)
		}
	}
	for _, sql := range []string{`UPDATE log SET actor = 'x'`, `DELETE FROM log`, `TRUNCATE log`} {
		if _, err := w.DB().Exec(context.Background(), sql); err == nil {
			t.Errorf("%s was done", sql)
		}
	}
}

func TestSystemsSeeOnlyWhatIsTheirs(t *testing.T) {
	w := newWorld(t)
	w.publish("p", "startEvent:s scriptTask:t endEvent:e", "s>t\nt>e", func(m *Model) { script(m, "t", "throw {code: 'X', message: 'about ' + who}") })
	_, one := w.Key(permRun)
	_, two := w.Key(permRun)
	id := w.read(w.as(one, headers{headerMediator: "MN/GOV/1001/permits", headerPerson: "saraa"}, 201, "POST", "/processes/p/start", `{"values":{"who":"Bat"}}`)).str("id")
	w.as(one, nil, 200, "GET", "/v1/instances/"+id+"/values", "")
	w.as(two, nil, 403, "GET", "/v1/instances/"+id+"/values", "")
	if mine, theirs := w.as(one, nil, 200, "GET", "/instances/"+id, "").Body.String(), w.as(two, nil, 200, "GET", "/instances/"+id, "").Body.String()+w.as(two, nil, 200, "GET", "/instances?processId=p", "").Body.String(); !strings.Contains(mine, "about Bat") || strings.Contains(theirs, "Bat") {
		t.Errorf("one sees %s and the other %s", mine, theirs)
	}
	for _, path := range []string{"/v1/instances/" + id, "/v1/log", "/v1/overview", "/v1/processes", "/v1/tasks", "/scim/v2/Users", "/v1/connections"} {
		w.as(two, nil, 403, "GET", path, "")
		w.as("", nil, 401, "GET", path, "")
	}
	stopped := w.start("p", `{"who":"Saraa"}`)
	if o := w.read(w.as(two, nil, 201, "POST", "/instances/"+stopped+"/stop", "")); o.str("state") != "stopped" || o.get("error") != nil {
		t.Errorf("who stops another's instance sees %v", o)
	}
	w.as(one, headers{headerMediator: "MN/GOV"}, 400, "GET", "/processes", "")
	line := w.do(200, "GET", "/v1/log?instance="+id+"&action=started", "")
	if line.str("log", 0, "affiliation") != "MN/GOV/1001" || line.str("log", 0, "person") != "saraa" || !strings.HasPrefix(line.str("log", 0, "actor"), "client:") {
		t.Errorf("the log has %v", line)
	}
	if o := w.do(200, "GET", "/v1/processes", ""); o.len("processes") != 1 || o.str("processes", 0, "key") != "p" {
		t.Errorf("the designer lists %v", o)
	}
	o := w.do(200, "GET", "/v1/overview", "")
	if o.get("failed") != 1.0 || o.get("stopped") != 1.0 || o.get("healthy") != true || o.len("days") != 14 || o.str("processes", 0, "key") != "p" {
		t.Errorf("the overview is %v", o)
	}
}

// An administrator who starts a process at the block's page has said who they
// are by signing in, whether or not the platform gave the block their name. A
// system still has to say it.
func TestAnAdministratorStartsAProcessByHand(t *testing.T) {
	w := newWorld(t)
	w.publish("p", "startEvent:s endEvent:e", "s>e", nil)
	start := func(admin bool) (any, error) {
		route := chi.NewRouteContext()
		route.URLParams.Add("processId", "p")
		req := httptest.NewRequest("POST", "/processes/p/start", strings.NewReader(`{"values":{}}`))
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, route))
		return w.g.startProcess(request{Request: req, W: httptest.NewRecorder(), By: blockapi.Who{Actor: "user:1"}, Admin: admin})
	}
	if _, err := start(true); err != nil {
		t.Errorf("an administrator was refused: %v", err)
	}
	if _, err := start(false); err == nil {
		t.Error("a system started a process for nobody")
	}
}

// GovStack's own API, as its document has it.
func TestGovStack(t *testing.T) {
	w := newWorld(t)
	body := func(name string) string {
		m := drawn(t, "startEvent:s userTask:u endEvent:e", "s>u\nu>e", func(m *Model) {
			m.byID["s"].Fields = []Field{{Name: "amount", Type: "number", Required: true}}
		})
		m.Key = "loan"
		return string(encode(definition{Name: name, Type: "Private", ProcessBody: []property{{"bpmn", string(m.writeBPMN())}}}))
	}
	made := w.do(201, "POST", "/processes", body("Loan"))
	id := made.str("id")
	if made.str("processDefinition", "name") != "Loan" || made.str("name") != "Loan" || made.get("isExecutable") != true {
		t.Errorf("it was made as %v", made)
	}
	w.do(409, "POST", "/processes", body("Loan"))
	w.do(400, "POST", "/processes", `{"name":"x"}`)
	list := w.do(200, "GET", "/processes", "")
	if list.len("all") != 1 || list.str("all", 0, "id") != id || list.str("all", 0, "processBody", 0, "code") != "amount" {
		t.Errorf("the list is %v", list)
	}
	one := w.do(200, "GET", "/processes/"+id, "")
	if m, err := readBPMN(strings.NewReader(one.str("processBody", 0, "value"))); err != nil || m.Key != "loan" {
		t.Errorf("it is given back as %v %v", m, err)
	}
	w.do(400, "POST", "/processes/"+id+"/start", `{"processStartedBy":"x","InstanceValues":[]}`)
	i := w.do(201, "POST", "/processes/"+id+"/start", `{"processStartedBy":"x","InstanceValues":[{"code":"amount","value":"100"}]}`)
	if i.str("processRef") != id || i.str("initTime") == "" || i.str("state") != "running" || i.get("ended") != false {
		t.Errorf("it started as %v", i)
	}
	w.do(204, "PUT", "/processes/"+id, body("Loans"))
	if list := w.do(200, "GET", "/processes", ""); list.str("all", 0, "name") != "Loans" || list.str("all", 0, "version") != "2" {
		t.Errorf("the list is %v", list)
	}
	if n := w.do(200, "GET", "/instances/?processId="+id, "").len("all"); n != 1 {
		t.Errorf("there are %d", n)
	}
	if end := w.do(201, "POST", "/instances/"+i.str("id")+"/stop", ""); end.str("state") != "stopped" || end.str("endTime") == "" {
		t.Errorf("it stopped as %v", end)
	}
	w.do(404, "GET", "/processes/00000000-0000-0000-0000-000000000000", "")
	w.do(404, "GET", "/instances/nothing", "")
	w.do(409, "DELETE", "/processes/"+id, "")
	w.exec(`DELETE FROM instances`)
	w.do(200, "DELETE", "/processes/"+id, "")
}

func TestDrafts(t *testing.T) {
	w := newWorld(t)
	o := w.do(201, "POST", "/v1/processes", `{"key":"d","name":"Draft","isExecutable":true,"nodes":[{"id":"s","type":"startEvent","x":0,"y":0}],"flows":[]}`)
	if o.len("faults") == 0 {
		t.Error("nothing is wrong with half a process")
	}
	w.do(422, "POST", "/v1/processes/d/publish", "")
	w.do(404, "POST", "/processes/d/start", `{"processStartedBy":"x"}`)
	w.do(400, "PUT", "/v1/processes/d/draft", `{"key":"other","name":"n"}`)
	raw, err := os.ReadFile("testdata/bpmn-io.bpmn")
	if err != nil {
		t.Fatal(err)
	}
	xml := headers{"Content-Type": "application/xml"}
	checked := w.read(w.as(w.key, xml, 200, "POST", "/v1/check", string(raw)))
	if checked.str("model", "name") != "Permit office" || checked.len("faults") != 0 {
		t.Errorf("it is read as %v", checked)
	}
	w.as(w.key, xml, 201, "POST", "/v1/processes", string(raw))
	w.do(200, "POST", "/v1/processes/Process_1/publish", "")
	rec := w.as(w.key, nil, 200, "GET", "/v1/processes/Process_1/bpmn?version=1", "")
	if rec.Header().Get("Content-Type") != "application/xml; charset=utf-8" || !strings.Contains(rec.Body.String(), "Within 30 days") {
		t.Errorf("the file is %s", rec.Body)
	}
	w.do(204, "DELETE", "/v1/processes/Process_1", "")
	w.do(404, "GET", "/v1/processes/Process_1", "")
}

// A draft may be half a process, and is still not to end the block.
func TestADraftWithoutRightIDsIsNotWrittenAsAFile(t *testing.T) {
	w := newWorld(t)
	w.do(400, "POST", "/v1/processes", `{"key":"none","name":"n","nodes":[null],"flows":[]}`)
	w.do(400, "POST", "/v1/check", `{"key":"none","name":"n","nodes":[],"flows":[null]}`)
	w.do(404, "GET", "/v1/processes/none", "")
	for key, nodes := range map[string]string{
		"empty":  `{"id":"","type":"subProcess","x":0,"y":0}`,
		"itself": `{"id":"a","type":"subProcess","x":0,"y":0},{"id":"a","type":"subProcess","parent":"a","x":0,"y":0}`,
	} {
		if o := w.do(201, "POST", "/v1/processes", `{"key":"`+key+`","name":"n","isExecutable":true,"nodes":[`+nodes+`],"flows":[]}`); o.len("faults") == 0 {
			t.Errorf("%s has no fault", key)
		}
		if o := w.do(422, "GET", "/v1/processes/"+key+"/bpmn", ""); o.len("details") == 0 {
			t.Errorf("%s: %v", key, o)
		}
	}
	// One from before that has nothing for an element can be opened and saved anew.
	w.exec(`UPDATE processes SET draft = jsonb_set(draft::jsonb, '{nodes}', '[null]') WHERE key = 'empty'`)
	if o := w.do(200, "GET", "/v1/processes/empty", ""); o.len("faults") == 0 {
		t.Errorf("it is %v", o)
	}
	w.do(422, "GET", "/v1/processes/empty/bpmn", "")
	w.do(200, "PUT", "/v1/processes/empty/draft", `{"key":"empty","name":"n","nodes":[{"id":"t","type":"task","x":0,"y":0}],"flows":[]}`)
	w.do(200, "GET", "/v1/processes/empty/bpmn", "")
}

func TestSCIM(t *testing.T) {
	w := newWorld(t)
	rec := w.as(w.key, nil, 201, "POST", "/scim/v2/Users", `{"schemas":["`+"urn:ietf:params:scim:schemas:core:2.0:User"+`"],"userName":"bat","externalId":"x1","name":{"givenName":"Bat","familyName":"Dorj"},"emails":[{"value":"bat@example.mn","type":"work","primary":true}],"active":true,"title":"x"}`)
	if rec.Header().Get("Content-Type") != "application/scim+json" {
		t.Errorf("it is %s", rec.Header().Get("Content-Type"))
	}
	one := "/scim/v2/Users/" + w.read(rec).str("id")
	other := w.do(201, "POST", "/scim/v2/Users", `{"userName":"saraa"}`).str("id")
	if o := w.do(409, "POST", "/scim/v2/Users", `{"userName":"BAT"}`); o.str("scimType") != "uniqueness" || o.str("status") != "409" {
		t.Errorf("it answered %v", o)
	}
	w.do(400, "POST", "/scim/v2/Users", `{"userName":" "}`)
	found := w.do(200, "GET", `/scim/v2/Users?filter=userName%20eq%20%22Bat%22`, "")
	if found.get("totalResults") != 1.0 || found.str("Resources", 0, "name", "givenName") != "Bat" {
		t.Errorf("it found %v", found)
	}
	w.do(400, "GET", `/scim/v2/Users?filter=title%20eq%20%22x%22`, "")
	if o := w.do(200, "GET", "/scim/v2/Users?startIndex=2&count=1", ""); o.get("totalResults") != 2.0 || o.len("Resources") != 1 || o.str("Resources", 0, "userName") != "saraa" {
		t.Errorf("the second page is %v", o)
	}
	p := w.do(200, "PATCH", one, `{"schemas":["`+"urn:ietf:params:scim:api:messages:2.0:PatchOp"+`"],"Operations":[{"op":"Replace","path":"name.givenName","value":"Bold"},{"op":"remove","path":"externalId"},{"op":"replace","value":{"id":"`+other+`","displayName":"B","active":"False","emails":[{"value":"b@example.mn"}]}}]}`)
	if p.str("name", "givenName") != "Bold" || p.str("name", "familyName") != "Dorj" || p.get("externalId") != nil || p.get("active") != false || p.str("displayName") != "B" || p.get("emails", 0, "type") != nil || "/scim/v2/Users/"+p.str("id") != one {
		t.Errorf("it was changed to %v", p)
	}
	w.do(400, "PATCH", one, `{"Operations":[{"op":"replace","path":"emails[type eq \"work\"].value","value":"x"}]}`)
	w.do(400, "PATCH", one, `{"Operations":[{"op":"replace","path":"active","value":"perhaps"}]}`)
	if o := w.do(200, "PUT", one, `{"userName":"bat"}`); o.get("displayName") != nil || o.get("active") != true {
		t.Errorf("it was replaced by %v", o)
	}

	group := "/scim/v2/Groups/" + w.do(201, "POST", "/scim/v2/Groups", `{"displayName":"clerks"}`).str("id")
	id := strings.TrimPrefix(one, "/scim/v2/Users/")
	members := func(o object) int { return o.len("members") }
	if o := w.do(200, "PATCH", group, `{"Operations":[{"op":"add","path":"members","value":[{"value":"`+id+`"},{"value":"`+other+`"},{"value":"`+id+`"}]}]}`); members(o) != 2 {
		t.Errorf("the group is %v", o)
	}
	if o := w.do(200, "PATCH", group, `{"Operations":[{"op":"remove","path":"members[value eq \"`+id+`\"]"},{"op":"replace","value":{"displayName":"Clerks"}}]}`); members(o) != 1 || o.str("displayName") != "Clerks" {
		t.Errorf("the group is %v", o)
	}
	if o := w.do(200, "GET", "/scim/v2/Users/"+other, ""); o.str("groups", 0, "display") != "Clerks" {
		t.Errorf("the person is %v", o)
	}
	w.do(400, "PATCH", group, `{"Operations":[{"op":"add","path":"members","value":[{"value":"`+strings.Repeat("0", 8)+`-0000-0000-0000-000000000000"}]}]}`)
	w.do(400, "POST", "/scim/v2/Groups", `{"displayName":"a,b"}`)
	if o := w.do(200, "PATCH", group, `{"Operations":[{"op":"remove","path":"members"}]}`); members(o) != 0 {
		t.Errorf("the group is %v", o)
	}
	w.do(204, "DELETE", group, "")
	w.do(204, "DELETE", one, "")
	w.do(404, "GET", one, "")
	w.do(200, "GET", "/scim/v2/ServiceProviderConfig", "")
	if n := w.do(200, "GET", "/scim/v2/ResourceTypes", "").len("Resources"); n != 2 {
		t.Errorf("there are %d kinds", n)
	}
}

func TestTooMuchIsAnErrorOfTheProcess(t *testing.T) {
	w := newWorld(t)
	w.neighbour("big", func(int, *http.Request, string) (int, string) { return 200, `"` + strings.Repeat("x", 1000000) + `"` })
	w.publish("p", "startEvent:s serviceTask:c endEvent:e", "s>c\nc>e", func(m *Model) {
		m.byID["c"].Call = &Call{Connection: "big", Method: "GET", Path: "/"}
		m.byID["c"].Loop = &Loop{Over: "6", Sequential: true, Collect: "vars.r", Into: "all"}
		m.byID["c"].Outputs = []Value{{"r", "response.body"}}
	})
	id := w.start("p", `{}`)
	w.work()
	if got := w.isAt(id, "failed").str("instance", "error"); !strings.Contains(got, "TOO_LARGE") {
		t.Errorf("it failed with %s", got)
	}
	// A timer that goes on into too much does not hold up the others.
	w.publish("late", "startEvent:s intermediateCatchEvent:c scriptTask:t endEvent:e", "s>c\nc>t\nt>e", func(m *Model) {
		m.byID["c"].Event = &Event{Kind: kindTimer, After: "PT1H"}
		script(m, "t", "if (vars.big) vars.x = new Array(5000000).join('x')")
	})
	big, small := w.start("late", `{"big":true}`), w.start("late", `{}`)
	w.exec(`UPDATE waits SET due_at = now() - interval '1 hour' WHERE instance_id = $1`, big)
	w.exec(`UPDATE waits SET due_at = now() WHERE instance_id = $1`, small)
	w.work()
	w.isAt(small, "completed")
	if o := w.do(200, "GET", "/v1/instances/"+big, ""); !slices.Contains([]string{"running", "failed"}, o.str("instance", "state")) {
		t.Errorf("it is %v", o.get("instance"))
	}
}

func TestSubscribersAreTold(t *testing.T) {
	w := newWorld(t)
	c, _ := w.Key(permRun, permTasks, blocksdk.PermWebhooks)
	_ = c
	w.publish("p", "startEvent:s userTask:u endEvent:e", "s>u\nu>e", nil)
	w.do(201, "POST", "/instances/"+w.start("p", `{}`)+"/stop", "")
	if n := w.count(`SELECT count(*) FROM tasks WHERE outcome = 'cancelled'`); n != 1 {
		t.Errorf("%d tasks were taken back", n)
	}
}

// An application is paid for, looked at, and can be withdrawn at any step: what
// was paid is then given back.
func TestAWithdrawnApplicationIsPaidBack(t *testing.T) {
	w := newWorld(t)
	var asked []string
	w.neighbour("bank", func(n int, r *http.Request, body string) (int, string) {
		asked = append(asked, r.Method+" "+r.URL.Path)
		return 200, fmt.Sprintf(`{"id":"p%d"}`, n)
	})
	w.publish("permit", `startEvent:s businessRuleTask:fee serviceTask:take boundaryEvent:un serviceTask:give userTask:look endEvent:e
		subProcess:back startEvent:back.s intermediateThrowEvent:back.undo endEvent:back.e
		subProcess:note startEvent:note.s scriptTask:note.t endEvent:note.e
		subProcess:big startEvent:big.s userTask:big.chief endEvent:big.e`, `
		s>fee
		fee>take
		take>look
		look>e
		back.s>back.undo
		back.undo>back.e
		note.s>note.t
		note.t>note.e
		big.s>big.chief
		big.chief>big.e`, func(m *Model) {
		m.byID["fee"].Rules = []Rule{{When: "area < 100", Set: []Value{{"fee", "0"}}}, {Set: []Value{{"fee", "area * 10"}}}}
		m.byID["take"].Call, m.byID["take"].Outputs = &Call{Connection: "bank", Method: "POST", Path: "/payments"}, []Value{{"payment", "response.body.id"}}
		m.byID["give"].Call = &Call{Connection: "bank", Method: "DELETE", Path: "=`/payments/${payment}`"}
		undone(m, "take", "un", "give")
		for _, id := range []string{"back", "note", "big"} {
			m.byID[id].ByEvent = true
		}
		m.byID["back.s"].Event, m.byID["back.undo"].Event = &Event{Kind: kindMessage, Name: "withdrawn", Key: "number"}, &Event{Kind: kindCompensate}
		m.byID["note.s"].Event, m.byID["note.s"].KeepsRunning, m.byID["note.s"].Outputs = &Event{Kind: kindMessage, Name: "note", Key: "number"}, true, []Value{{"last", "message.text"}}
		script(m, "note.t", "vars.notes = (vars.notes || '') + last")
		m.byID["big.s"].Event, m.byID["big.s"].KeepsRunning = &Event{Kind: kindCondition, When: "fee > 5000"}, true
	})
	message := func(name, key, values string, status int) {
		t.Helper()
		w.do(status, "POST", "/v1/messages", `{"name":"`+name+`","key":"`+key+`","values":`+values+`,"keepSeconds":60}`)
	}
	message("note", "1", `{"text":"a"}`, 202) // both came before the application did
	message("note", "1", `{"text":"b"}`, 202)
	id := w.start("permit", `{"number":1,"area":200}`)
	w.work()
	message("note", "1", `{"text":"c"}`, 202)
	o := w.isAt(id, "running")
	if got := o.get("instance", "values", "notes"); got != "abc" || o.len("places") != 1 {
		t.Errorf("the notes are %v, and it stands at %v", got, o.get("places"))
	}
	w.do(200, "PUT", "/v1/instances/"+id+"/values", `{"values":{"fee":9000}}`)
	if o = w.isAt(id, "running"); o.len("places") != 3 {
		t.Errorf("the chief is not asked: %v", o.get("places"))
	}
	message("withdrawn", "1", `{}`, 202)
	if o = w.isAt(id, "running"); o.str("places", 1, "for") != "undo" || w.count(`SELECT count(*) FROM tasks WHERE closed_at IS NULL`) != 0 {
		t.Errorf("it stands at %v", o.get("places"))
	}
	w.work()
	w.isAt(id, "completed")
	if want := []string{"POST /payments", "DELETE /payments/p1"}; !slices.Equal(asked, want) {
		t.Errorf("the bank was asked %v", asked)
	}
	if w.count(`SELECT count(*) FROM waits`) != 0 || w.count(`SELECT count(*) FROM log WHERE action = 'decided' AND detail->>'rule' = '2'`) != 1 {
		t.Error("something waits still, or the log does not say which rule it was")
	}

	// When it is over, a message about it is nobody's.
	id = w.start("permit", `{"number":2,"area":50}`)
	w.work()
	w.do(201, "POST", "/scim/v2/Users", `{"userName":"bat"}`)
	w.person("bat", 200, "POST", "/v1/tasks/"+w.onlyTask("permit")+"/complete", `{}`)
	w.isAt(id, "completed")
	w.do(404, "POST", "/v1/messages", `{"name":"withdrawn","key":"2"}`)
}
