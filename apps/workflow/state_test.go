package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// drawn makes a model of elements, "type:id", and arrows, "a>b" with a condition
// after a space. x.y is y inside the sub-process x.
func drawn(t *testing.T, elements, arrows string, more func(*Model)) *Model {
	t.Helper()
	m := &Model{Key: "p", Name: "P", Executable: true}
	for i, text := range strings.Fields(elements) {
		kind, id, _ := strings.Cut(text, ":")
		parent := ""
		if up, _, nested := strings.Cut(id, "."); nested {
			parent = up
		}
		m.Nodes = append(m.Nodes, &Node{ID: id, Type: kind, Parent: parent, X: i * 100, Y: 100, W: 80, H: 60})
	}
	for i, text := range strings.Split(arrows, "\n") {
		way, condition, _ := strings.Cut(strings.TrimSpace(text), " ")
		if way == "" {
			continue
		}
		from, to, _ := strings.Cut(way, ">")
		m.Flows = append(m.Flows, &Flow{ID: fmt.Sprintf("f%d", i), From: from, To: to, Condition: condition})
	}
	m.index()
	if more != nil {
		more(m)
		m.index()
	}
	if faults := m.check(); len(faults) > 0 {
		t.Fatalf("the model is not valid: %v", faults)
	}
	return m
}

func script(m *Model, id, text string) { m.byID[id].Script = text }

// begun runs a process from its start with these values.
func begun(t *testing.T, m *Model, vars map[string]any) *running {
	t.Helper()
	n := 0
	x := &running{m: m, st: begin(m), now: time.Now(), newID: func() string { n++; return fmt.Sprintf("w%d", n) }, started: map[string]any{}}
	if vars != nil {
		x.st.Scopes[root].Vars = vars
	}
	x.spawn(m.plainStart("").ID, root)
	x.on(t)
	return x
}

func (x *running) on(t *testing.T) {
	t.Helper()
	if err := x.run(); err != nil {
		t.Fatal(err)
	}
}

func (x *running) at() []string {
	out := []string{}
	for _, t := range x.st.Tokens {
		out = append(out, t.Node+"/"+t.For)
	}
	slices.Sort(out)
	return out
}

func (x *running) value(name string) any { return x.st.Scopes[root].Vars[name] }

func (x *running) standsAt(t *testing.T, want ...string) {
	t.Helper()
	if got := x.at(); !slices.Equal(got, want) {
		t.Fatalf("it stands at %v and not at %v; values %v; ended %q %s", got, want, x.st.Scopes[root].Vars, x.ended, x.error)
	}
}

func (x *running) isOver(t *testing.T, how string) {
	t.Helper()
	if x.ended != how {
		t.Fatalf("it is %q and not %q: it stands at %v, %s; values %v", x.ended, how, x.at(), x.error, x.st.Scopes[root].Vars)
	}
}

// do finishes the work of the first token that stands in an element.
func (x *running) do(t *testing.T, node string, extra, plain map[string]any) {
	t.Helper()
	for _, k := range x.st.Tokens {
		if k.Node == node {
			if err := x.answered(k, extra, plain); err != nil {
				t.Fatal(err)
			}
			x.on(t)
			return
		}
	}
	t.Fatalf("nothing stands in %s but %v", node, x.at())
}

func (x *running) come(t *testing.T, node string, values map[string]any) {
	t.Helper()
	for _, w := range x.st.Waits {
		if w.Node == node {
			if err := x.happened(w, values); err != nil {
				t.Fatal(err)
			}
			x.on(t)
			return
		}
	}
	t.Fatalf("nothing waits at %s", node)
}

func TestGateways(t *testing.T) {
	m := drawn(t, "startEvent:s exclusiveGateway:x scriptTask:big scriptTask:small exclusiveGateway:j parallelGateway:fork userTask:a userTask:b parallelGateway:join endEvent:e", `
		s>x
		x>big amount > 100
		x>small
		big>j
		small>j
		j>fork
		fork>a
		fork>b
		a>join
		b>join
		join>e`, func(m *Model) {
		m.byID["x"].Default = "f3"
		script(m, "big", "vars.size = 'big'")
		script(m, "small", "vars.size = 'small'; vars.seen = amount")
	})
	x := begun(t, m, map[string]any{"amount": 500.0})
	if x.value("size") != "big" {
		t.Errorf("the condition took the wrong way: %v", x.value("size"))
	}
	x.standsAt(t, "a/task", "b/task")
	x.do(t, "a", nil, nil)
	x.standsAt(t, "b/task", "join/join")
	x.do(t, "b", nil, nil)
	x.isOver(t, "completed")
	if x = begun(t, m, map[string]any{"amount": 5.0}); x.value("size") != "small" || x.value("seen") != 5.0 {
		t.Errorf("the default flow was not taken: %v", x.st.Scopes[root].Vars)
	}
	// Two tokens by one arrow are not one by each.
	two := drawn(t, "startEvent:s parallelGateway:f task:a task:b exclusiveGateway:one userTask:u parallelGateway:join endEvent:e", `
		s>f
		f>a
		f>b
		f>u
		a>one
		b>one
		one>join
		u>join
		join>e`, nil)
	y := begun(t, two, nil)
	y.standsAt(t, "join/join", "join/join", "u/task")
	y.do(t, "u", nil, nil)
	y.standsAt(t, "join/join")
}

func TestAnInclusiveJoinWaitsForWhatCanStillCome(t *testing.T) {
	m := drawn(t, "startEvent:s inclusiveGateway:i userTask:a userTask:b userTask:c inclusiveGateway:join endEvent:e", `
		s>i
		i>a vars.a
		i>b vars.b
		i>c vars.c
		a>join
		b>join
		c>join
		join>e`, nil)
	x := begun(t, m, map[string]any{"a": true, "b": true, "c": false})
	x.standsAt(t, "a/task", "b/task")
	x.do(t, "a", nil, nil)
	x.standsAt(t, "b/task", "join/join")
	x.do(t, "b", nil, nil)
	x.isOver(t, "completed")
	x = begun(t, m, map[string]any{"c": true})
	x.do(t, "c", nil, nil)
	x.isOver(t, "completed")
	x = begun(t, m, map[string]any{})
	x.standsAt(t, "i/repair") // no way out
}

func TestAnEventGatewayTakesTheFirst(t *testing.T) {
	m := drawn(t, "startEvent:s eventBasedGateway:g intermediateCatchEvent:paid intermediateCatchEvent:late scriptTask:yes scriptTask:no endEvent:e", `
		s>g
		g>paid
		g>late
		paid>yes
		late>no
		yes>e
		no>e`, func(m *Model) {
		m.byID["paid"].Event = &Event{Kind: kindMessage, Name: "paid", Key: "invoice"}
		m.byID["late"].Event = &Event{Kind: kindTimer, After: "P3D"}
		script(m, "yes", "vars.got = amount")
		script(m, "no", "vars.got = 'late'")
	})
	x := begun(t, m, map[string]any{"invoice": 7.0})
	if len(x.st.Waits) != 2 || x.st.Waits[0].Key != "7" || time.Until(x.st.Waits[1].Due) < 71*time.Hour {
		t.Fatalf("it waits for %+v", x.st.Waits)
	}
	x.come(t, "paid", map[string]any{"amount": 90.0})
	x.isOver(t, "completed")
	if x.value("got") != 90.0 || len(x.st.Waits) != 0 {
		t.Errorf("it got %v and waits for %v", x.value("got"), x.st.Waits)
	}
	x = begun(t, m, map[string]any{"invoice": "7"})
	x.come(t, "late", map[string]any{})
	if x.isOver(t, "completed"); x.value("got") != "late" {
		t.Errorf("it got %v", x.value("got"))
	}
}

func TestSubProcessesSeeTheirParent(t *testing.T) {
	m := drawn(t, "startEvent:s subProcess:sub startEvent:sub.s scriptTask:sub.t userTask:sub.u endEvent:sub.e endEvent:e boundaryEvent:late scriptTask:l endEvent:e2", `
		s>sub
		sub.s>sub.t
		sub.t>sub.u
		sub.u>sub.e
		sub>e
		late>l
		l>e2`, func(m *Model) {
		m.byID["sub"].Inputs = []Value{{"mine", "total * 2"}}
		m.byID["sub"].Outputs = []Value{{"given", "mine + 1"}}
		script(m, "sub.t", "vars.mine += 1; vars.total = 5; vars.fresh = true")
		script(m, "l", "vars.late = true")
		m.byID["late"].AttachedTo, m.byID["late"].Event = "sub", &Event{Kind: kindTimer, After: "PT1H"}
	})
	x := begun(t, m, map[string]any{"total": 10.0})
	x.standsAt(t, "sub.u/task", "sub/scope")
	if x.value("total") != 5.0 || x.value("mine") != nil || x.value("fresh") != true {
		t.Errorf("the values are %v", x.st.Scopes[root].Vars)
	}
	x.do(t, "sub.u", nil, nil)
	x.isOver(t, "completed")
	if x.value("given") != 22.0 {
		t.Errorf("the sub-process gave %v", x.value("given"))
	}
	x = begun(t, m, map[string]any{"total": 10.0})
	x.effects = nil
	x.come(t, "late", nil)
	x.isOver(t, "completed")
	if x.value("late") != true || x.value("given") != nil || len(x.effects) != 1 || x.effects[0].kind != "drop" || len(x.st.Scopes) != 1 {
		t.Errorf("an interrupted sub-process leaves %v, %v", x.st.Scopes, x.effects)
	}
}

func TestLoops(t *testing.T) {
	m := drawn(t, "startEvent:s userTask:ask endEvent:e", "s>ask\nask>e", func(m *Model) {
		m.byID["ask"].Loop = &Loop{Over: "people", Item: "who", Collect: "({who: who, says: vars.says})", Into: "answers"}
		m.byID["ask"].Outputs = []Value{{"says", "form.says"}}
		m.byID["ask"].Task = &Task{Assignee: "=who"}
	})
	x := begun(t, m, map[string]any{"people": []any{"a", "b", "c"}})
	x.standsAt(t, "ask/scope", "ask/task", "ask/task", "ask/task")
	if got := x.effects[1].job.(taskJob).Assignee; got != "b" {
		t.Errorf("the second is asked of %s", got)
	}
	for _, says := range []string{"x", "y", "z"} {
		for _, k := range x.st.Tokens {
			if k.Round {
				if err := x.answered(k, map[string]any{"form": map[string]any{"says": says}}, nil); err != nil {
					t.Fatal(err)
				}
				x.on(t)
				break
			}
		}
	}
	x.isOver(t, "completed")
	if want := []any{map[string]any{"who": "a", "says": "x"}, map[string]any{"who": "b", "says": "y"}, map[string]any{"who": "c", "says": "z"}}; !reflect.DeepEqual(x.value("answers"), want) {
		t.Errorf("it collected %v", x.value("answers"))
	}

	m.byID["ask"].Loop.Sequential, m.byID["ask"].Loop.Until = true, "vars.says === 'enough'"
	x = begun(t, m, map[string]any{"people": []any{"a", "b", "c"}})
	x.standsAt(t, "ask/scope", "ask/task")
	first := x.st.Tokens[1]
	if err := x.answered(first, map[string]any{"form": map[string]any{"says": "enough"}}, nil); err != nil {
		t.Fatal(err)
	}
	x.on(t)
	x.isOver(t, "completed")
	if x = begun(t, m, map[string]any{"people": []any{}}); x.ended != "completed" || len(x.value("answers").([]any)) != 0 {
		t.Errorf("a loop over nothing: %v", x.at())
	}
	if x = begun(t, m, map[string]any{"people": "many"}); x.at()[0] != "ask/repair" {
		t.Errorf("a loop over a text: %v", x.at())
	}
}

func TestErrorsGoToWhoeverTakesThem(t *testing.T) {
	m := drawn(t, "startEvent:s subProcess:sub startEvent:sub.s scriptTask:sub.t endEvent:sub.e endEvent:sub.bad exclusiveGateway:sub.x endEvent:e boundaryEvent:poor boundaryEvent:any endEvent:e2 endEvent:e3", `
		s>sub
		sub.s>sub.t
		sub.t>sub.x
		sub.x>sub.e money > 0
		sub.x>sub.bad
		sub>e
		poor>e2
		any>e3`, func(m *Model) {
		m.byID["sub.x"].Default = "f5"
		m.byID["sub.bad"].Event = &Event{Kind: kindError, Name: "POOR"}
		script(m, "sub.t", "if (money > 100) throw {code: 'RICH', message: 'too much'}; if (money > 50) nothing.here()")
		m.byID["poor"].AttachedTo, m.byID["poor"].Event, m.byID["poor"].Outputs = "sub", &Event{Kind: kindError, Name: "POOR"}, []Value{{"why", "'poor'"}}
		m.byID["any"].AttachedTo, m.byID["any"].Event, m.byID["any"].Outputs = "sub", &Event{Kind: kindError}, []Value{{"why", "error.code + ' ' + error.message"}}
	})
	for money, want := range map[float64]any{1: nil, 0: "poor", 200: "RICH too much"} {
		x := begun(t, m, map[string]any{"money": money})
		if x.isOver(t, "completed"); x.value("why") != want {
			t.Errorf("with %v: %v, want %v", money, x.value("why"), want)
		}
	}
	if x := begun(t, m, map[string]any{"money": 60.0}); !strings.HasPrefix(asText(x.value("why")), "SCRIPT ReferenceError") {
		t.Errorf("a broken script: %v", x.value("why"))
	}

	// Without anybody to take it, an error end fails the process, and anything
	// else waits to be repaired.
	alone := drawn(t, "startEvent:s scriptTask:t endEvent:e", "s>t\nt>e", func(m *Model) {
		script(m, "t", "if (!vars.ok) throw new Error('no')")
		m.byID["e"].Event = &Event{Kind: kindError, Name: "BAD"}
	})
	x := begun(t, alone, nil)
	x.standsAt(t, "t/repair")
	x.st.set(root, "ok", true)
	x.again(x.st.Tokens[0])
	x.on(t)
	if x.isOver(t, "failed"); x.code != "BAD" {
		t.Errorf("it failed with %s", x.code)
	}
}

func TestATerminateEndStopsTheRest(t *testing.T) {
	m := drawn(t, "startEvent:s parallelGateway:f userTask:slow task:quick endEvent:all endEvent:e", "s>f\nf>slow\nf>quick\nslow>e\nquick>all", func(m *Model) {
		m.byID["all"].Event = &Event{Kind: kindTerminate}
	})
	x := begun(t, m, nil)
	if x.isOver(t, "completed"); len(x.st.Tokens) != 0 || x.effects[len(x.effects)-1].kind != "drop" {
		t.Errorf("left are %v, %v", x.at(), x.effects)
	}
}

func TestAReminderDoesNotEndTheTask(t *testing.T) {
	m := drawn(t, "startEvent:s userTask:u endEvent:e boundaryEvent:remind sendTask:mail endEvent:e2", "s>u\nu>e\nremind>mail\nmail>e2", func(m *Model) {
		m.byID["remind"].AttachedTo, m.byID["remind"].KeepsRunning, m.byID["remind"].Event = "u", true, &Event{Kind: kindTimer, Every: "R2/P1D"}
		m.byID["mail"].Event, m.byID["mail"].Send = &Event{Kind: kindMessage, Name: "remind"}, &Send{Connection: "messaging", Path: "/v1/messages"}
	})
	x := begun(t, m, nil)
	due := x.st.Waits[0].Due
	x.come(t, "remind", nil)
	x.standsAt(t, "mail/call", "u/task")
	if next := x.st.Waits[0].Due; next.Sub(due) < 23*time.Hour {
		t.Errorf("the next reminder is at %v, after %v", next, due)
	}
	x.come(t, "remind", nil)
	if len(x.st.Waits) != 0 {
		t.Errorf("a third reminder would come: %+v", x.st.Waits[0])
	}
	x.do(t, "mail", nil, nil)
	x.do(t, "u", nil, nil)
	x.standsAt(t, "mail/call")
}

func TestAProcessThatNeverWaitsIsStopped(t *testing.T) {
	m := drawn(t, "startEvent:s task:a exclusiveGateway:x endEvent:e", "s>a\na>x\nx>a true\nx>e", func(m *Model) { m.byID["x"].Default = "f3" })
	if x := begun(t, m, nil); x.at()[0] != "a/repair" && x.at()[0] != "x/repair" {
		t.Errorf("it stands at %v", x.at())
	}
	for name, text := range map[string]string{"time": "for (;;) {}", "memory": "var a = []; for (;;) a.push(new Array(1000).join('x') + a.length)", "depth": "(function f() { f() })()",
		// These run in one step, in which the interpreter does not stop.
		"a pattern that backtracks": "/^(?!-)([A-Za-z]+[ -]?)+$/.test(vars.name)", "one that catches it": "for (;;) try { /^(?!-)([A-Za-z]+[ -]?)+$/.test(vars.name) } catch (e) {}",
		"repeat": "'x'.repeat(5e6)", "padStart": "'x'.padStart(1e9, 'ab')", "padEnd": "'x'.padEnd(1e9)", "join": "Array(1e9).join('ab')",
		"join of long ones": "var s = 'x'.repeat(4e6); [s, s].join()", "split": "var s = 'x'.repeat(4e6); (s + s).split('')"} {
		began := time.Now()
		_, _, err := run(scriptOf(text), map[string]any{"name": strings.Repeat("a", 40) + "!"}, nil)
		if err == nil || time.Since(began) > 3*time.Second || strings.Contains(err.Error(), "aaaa") {
			t.Errorf("%s: %v after %v", name, err, time.Since(began))
		}
	}
	// What is ordinary goes on as before.
	for text, want := range map[string]any{"'ab'.repeat(2) + 'x'.padStart(3) + 'x'.padEnd(3, '-')": "abab  xx--", "[1, null, [2, 'x']].join()": "1,,2,x", "[1, 2].join('-')": "1-2", "[1, [2, 3]] + ''": "1,2,3",
		"'a-b-c'.split('-', 2).length + 'a1b'.split(/\\d/)[1] + 'ab'.split().length": "2b1", "/^(?!-)[a-z]+$/.test('abc')": true, "Array.prototype.join.call({length: 2, 0: 'a', 1: 'b'}, '+')": "a+b"} {
		if v, err := evaluate(text, nil, nil); err != nil || v != want {
			t.Errorf("%s is %v %v", text, v, err)
		}
	}
	for _, text := range []string{"require('fs')", "process.exit(1)", "fetch('http://localhost')"} {
		if _, _, err := run(scriptOf(text), nil, nil); err == nil {
			t.Errorf("%s did something", text)
		}
	}
}

func TestTimes(t *testing.T) {
	now := time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC)
	for text, want := range map[string]string{"PT90M": "2026-01-31T11:30:00Z", "P1M": "2026-03-03T10:00:00Z", "P1Y2M3DT4H5M6S": "2027-04-03T14:05:06Z", "P2W": "2026-02-14T10:00:00Z",
		"2026-12-31": "2026-12-31T00:00:00Z", "2026-12-31T09:00:00+08:00": "2026-12-31T01:00:00Z", "2026-12-31T09:00": "2026-12-31T09:00:00Z"} {
		if at, err := moment(text, now); err != nil || at.UTC().Format(time.RFC3339) != want {
			t.Errorf("%s is %v %v, want %s", text, at, err, want)
		}
	}
	if at, err := moment("9999-12-31T23:59:59+14:00", now); err != nil { // as some write that there is no end
		t.Errorf("the last day is %v %v", at, err)
	}
	// What is later, or is so elsewhere, cannot be written as JSON.
	for _, text := range []string{"", "P", "PT", "P1DT", "P1.5D", "tomorrow", "2026-13-01", "P9999Y", "9999-12-31T23:59:59-08:00", "0000-01-01T00:00:00+08:00"} {
		if at, err := moment(text, now); err == nil {
			t.Errorf("%q is %v", text, at)
		}
	}
	zone = time.FixedZone("UB", 8*3600)
	defer func() { zone = time.UTC }()
	for text, want := range map[string]string{"0 9 * * 1-5": "2026-02-02T01:00:00Z", "R/PT1H": "2026-01-31T11:00:00Z", "R3/P1D": "2026-02-01T10:00:00Z"} {
		if at, _, err := cycle(text, now, -1); err != nil || at.UTC().Format(time.RFC3339) != want {
			t.Errorf("%s is next at %v %v, want %s", text, at.UTC(), err, want)
		}
	}
	for _, text := range []string{"", "R/PT1S", "R0/P1D", "R/P9999Y", "* * *", "@every 1s", "TZ=UTC 0 9 * * *", "0 0 31 2 *"} {
		if at, _, err := cycle(text, now, -1); err == nil {
			t.Errorf("%q is at %v", text, at)
		}
	}
}

func TestALinkGoesOnWhereItIsCaught(t *testing.T) {
	m := drawn(t, `startEvent:s inclusiveGateway:i userTask:a userTask:b intermediateThrowEvent:off intermediateThrowEvent:off2 intermediateCatchEvent:on inclusiveGateway:join
		endEvent:e subProcess:sub startEvent:sub.s intermediateThrowEvent:sub.off intermediateCatchEvent:sub.on endEvent:sub.e`, `
		s>i
		i>a vars.a
		i>b vars.b
		a>off
		b>join
		on>join
		join>sub
		sub>e
		sub.s>sub.off
		sub.on>sub.e
		i>off2 vars.c`, func(m *Model) {
		for _, id := range []string{"off", "off2", "on", "sub.off", "sub.on"} { // one name in each process
			m.byID[id].Event = &Event{Kind: kindLink, Name: "page 2"}
		}
	})
	x := begun(t, m, map[string]any{"a": true, "b": true})
	x.do(t, "b", nil, nil)
	x.standsAt(t, "a/task", "join/join") // what comes by the link is waited for
	x.do(t, "a", nil, nil)
	x.isOver(t, "completed")
	x = begun(t, m, map[string]any{"c": true})
	x.isOver(t, "completed")
}

func TestALoopGoesOnAsLongAsItsConditionHolds(t *testing.T) {
	m := drawn(t, "startEvent:s userTask:ask endEvent:e", "s>ask\nask>e", func(m *Model) {
		m.byID["ask"].Loop = &Loop{While: "!complete", Collect: "note", Into: "notes"}
	})
	x := begun(t, m, map[string]any{"complete": true})
	x.standsAt(t, "ask/scope", "ask/task") // it is asked once whatever the condition says
	round := func(values map[string]any) {
		t.Helper()
		for _, k := range x.st.Tokens {
			if k.Round {
				if err := x.answered(k, nil, values); err != nil {
					t.Fatal(err)
				}
				x.on(t)
				return
			}
		}
		t.Fatalf("no round goes on: %v", x.at())
	}
	round(map[string]any{"complete": false, "note": "a page is missing"})
	x.standsAt(t, "ask/scope", "ask/task")
	round(map[string]any{"complete": true, "note": "all there"})
	x.isOver(t, "completed")
	if want := []any{"a page is missing", "all there"}; !reflect.DeepEqual(x.value("notes"), want) {
		t.Errorf("it collected %v", x.value("notes"))
	}

	m.byID["ask"].Loop = &Loop{While: "!complete", First: true, Most: 2}
	x = begun(t, m, map[string]any{"complete": true})
	x.isOver(t, "completed")
	x = begun(t, m, map[string]any{"complete": false})
	round(nil)
	round(nil)
	x.isOver(t, "completed") // twice is enough

	count := drawn(t, "startEvent:s scriptTask:t endEvent:e", "s>t\nt>e", func(m *Model) {
		script(m, "t", "vars.n = (vars.n || 0) + round")
		m.byID["t"].Loop = &Loop{Most: 4}
	})
	if x = begun(t, count, nil); x.value("n") != 10.0 {
		t.Errorf("four rounds make %v", x.value("n"))
	}
	count.byID["t"].Loop = &Loop{While: "true"}
	if x = begun(t, count, nil); x.at()[0] != "t/repair" {
		t.Errorf("a loop without end stands at %v", x.at())
	}
	count.byID["t"].Loop = &Loop{While: "nothing.here"}
	if x = begun(t, count, nil); x.at()[0] != "t/repair" {
		t.Errorf("a loop with a broken condition stands at %v", x.at())
	}
}

func TestTheFirstRuleThatHoldsDecides(t *testing.T) {
	m := drawn(t, "startEvent:s businessRuleTask:fee endEvent:e boundaryEvent:none endEvent:e2", "s>fee\nfee>e\nnone>e2", func(m *Model) {
		m.byID["fee"].Rules = []Rule{
			{When: "vars.pensioner", Set: []Value{{"fee", "0"}, {"why", "'pensioner'"}}},
			{When: "area < 100", Set: []Value{{"fee", "5000"}}},
			{When: "area < 1000", Set: []Value{{"fee", "area * 100"}}},
		}
		m.byID["none"].AttachedTo, m.byID["none"].Event, m.byID["none"].Outputs = "fee", &Event{Kind: kindError, Name: "NO_RULE"}, []Value{{"why", "error.code"}}
	})
	for _, c := range []struct {
		vars     map[string]any
		fee, why any
		rule     int
	}{
		{map[string]any{"area": 50.0, "pensioner": true}, 0.0, "pensioner", 1},
		{map[string]any{"area": 50.0}, 5000.0, nil, 2},
		{map[string]any{"area": 200.0}, 20000.0, nil, 3},
		{map[string]any{"area": 2000.0}, nil, "NO_RULE", 0},
	} {
		x := begun(t, m, c.vars)
		x.isOver(t, "completed")
		if x.value("fee") != c.fee || x.value("why") != c.why {
			t.Errorf("%v gives %v because %v", c.vars, x.value("fee"), x.value("why"))
		}
		rule := 0
		for _, s := range x.steps {
			if s.action == "decided" {
				rule = s.detail["rule"].(int)
			}
		}
		if rule != c.rule {
			t.Errorf("the log says rule %d and not %d", rule, c.rule)
		}
	}
}

func TestAnEventSubProcessEndsWhatIsAroundIt(t *testing.T) {
	m := drawn(t, `startEvent:s parallelGateway:f userTask:look serviceTask:ask endEvent:e endEvent:e2
		subProcess:back startEvent:back.s userTask:back.u endEvent:back.e`, `
		s>f
		f>look
		f>ask
		look>e
		ask>e2
		back.s>back.u
		back.u>back.e`, func(m *Model) {
		m.byID["ask"].Call = &Call{Connection: "tax", Method: "GET", Path: "/"}
		m.byID["back"].ByEvent = true
		m.byID["back.s"].Event, m.byID["back.s"].Outputs = &Event{Kind: kindMessage, Name: "withdrawn", Key: "number"}, []Value{{"why", "message.why"}}
	})
	x := begun(t, m, map[string]any{"number": 7.0})
	x.standsAt(t, "ask/call", "look/task")
	if len(x.st.Waits) != 1 || x.st.Waits[0].Key != "7" {
		t.Fatalf("it waits for %+v", x.st.Waits)
	}
	x.effects = nil
	x.come(t, "back.s", map[string]any{"why": "moved away"})
	x.standsAt(t, "back.u/task", "back/scope")
	if len(x.effects) != 3 || x.effects[0].kind != "drop" || x.effects[1].kind != "drop" || len(x.st.Waits) != 0 || x.value("why") != "moved away" {
		t.Errorf("the rest is not over: %+v, %+v, %v", x.effects, x.st.Waits, x.st.Scopes[root].Vars)
	}
	x.do(t, "back.u", nil, nil)
	x.isOver(t, "completed")

	// A process that is over listens to nothing any more.
	x = begun(t, m, map[string]any{"number": 7.0})
	x.do(t, "look", nil, nil)
	x.do(t, "ask", nil, nil)
	if x.isOver(t, "completed"); len(x.st.Waits) != 0 {
		t.Errorf("it still waits for %+v", x.st.Waits)
	}
}

func TestAnEventSubProcessBesideWhatGoesOn(t *testing.T) {
	m := drawn(t, `startEvent:s subProcess:sub startEvent:sub.s userTask:sub.u endEvent:sub.e endEvent:e
		subProcess:sub.nag startEvent:sub.nag.s sendTask:sub.nag.mail endEvent:sub.nag.e`, `
		s>sub
		sub.s>sub.u
		sub.u>sub.e
		sub>e
		sub.nag.s>sub.nag.mail
		sub.nag.mail>sub.nag.e`, func(m *Model) {
		for _, id := range []string{"sub.nag.s", "sub.nag.mail", "sub.nag.e"} {
			m.byID[id].Parent = "sub.nag"
		}
		m.byID["sub.nag"].ByEvent = true
		m.byID["sub.nag.s"].Event, m.byID["sub.nag.s"].KeepsRunning = &Event{Kind: kindTimer, Every: "R2/P1D"}, true
		m.byID["sub.nag.mail"].Event, m.byID["sub.nag.mail"].Send = &Event{Kind: kindMessage, Name: "nag"}, &Send{Connection: "messaging", Path: "/v1/messages"}
	})
	x := begun(t, m, nil)
	x.standsAt(t, "sub.u/task", "sub/scope")
	x.come(t, "sub.nag.s", nil)
	x.standsAt(t, "sub.nag.mail/call", "sub.nag/scope", "sub.u/task", "sub/scope")
	x.come(t, "sub.nag.s", nil)
	if len(x.st.Waits) != 0 {
		t.Errorf("a third would come: %+v", x.st.Waits)
	}
	x.do(t, "sub.nag.mail", nil, nil)
	x.do(t, "sub.u", nil, nil)
	x.standsAt(t, "sub.nag.mail/call", "sub.nag/scope", "sub/scope") // the sub-process waits for the one that is left
	x.do(t, "sub.nag.mail", nil, nil)
	x.isOver(t, "completed")
	if len(x.st.Scopes) != 1 {
		t.Errorf("scopes are left: %v", x.st.Scopes)
	}
	x = begun(t, m, nil)
	x.do(t, "sub.u", nil, nil)
	if x.isOver(t, "completed"); len(x.st.Waits) != 0 {
		t.Errorf("it is over and waits for %+v", x.st.Waits)
	}
}

func TestAnErrorGoesToAnEventSubProcess(t *testing.T) {
	m := drawn(t, `startEvent:s scriptTask:t endEvent:bad boundaryEvent:poor endEvent:e
		subProcess:oops startEvent:oops.s scriptTask:oops.t endEvent:oops.e`, `
		s>t
		t>bad
		poor>e
		oops.s>oops.t
		oops.t>oops.e`, func(m *Model) {
		script(m, "t", "if (vars.code) throw {code: vars.code}")
		script(m, "oops.t", "vars.seen = error.code; if (error.code === 'WORSE') throw {code: 'AGAIN'}")
		m.byID["bad"].Event = &Event{Kind: kindError, Name: "END"}
		m.byID["poor"].AttachedTo, m.byID["poor"].Event = "t", &Event{Kind: kindError, Name: "POOR"}
		m.byID["oops"].ByEvent, m.byID["oops.s"].Event = true, &Event{Kind: kindError}
	})
	for code, seen := range map[string]any{"": "END", "POOR": nil, "RICH": "RICH"} {
		x := begun(t, m, map[string]any{"code": code})
		if x.isOver(t, "completed"); x.value("seen") != seen {
			t.Errorf("%q: the event sub-process saw %v and not %v", code, x.value("seen"), seen)
		}
	}
	// It does not take its own errors.
	x := begun(t, m, map[string]any{"code": "WORSE"})
	x.standsAt(t, "oops.t/repair", "oops/scope")
}

func TestAConditionComesWhenAValueMakesItTrue(t *testing.T) {
	m := drawn(t, `startEvent:s parallelGateway:f intermediateCatchEvent:both userTask:a scriptTask:quick endEvent:e endEvent:e2
		boundaryEvent:big userTask:chief endEvent:e3 subProcess:stop startEvent:stop.s endEvent:stop.e`, `
		s>f
		f>both
		f>a
		both>e
		a>quick
		quick>e2
		big>chief
		chief>e3
		stop.s>stop.e`, func(m *Model) {
		m.byID["both"].Event = &Event{Kind: kindCondition, When: "one && two"}
		m.byID["big"].AttachedTo, m.byID["big"].KeepsRunning, m.byID["big"].Event = "a", true, &Event{Kind: kindCondition, When: "vars.amount > 1000"}
		m.byID["stop"].ByEvent, m.byID["stop.s"].Event, m.byID["stop.s"].Outputs = true, &Event{Kind: kindCondition, When: "vars.found"}, []Value{{"stopped", "true"}}
		script(m, "quick", "vars.found = vars.finds")
	})
	set := func(x *running, name string, v any) {
		t.Helper()
		x.st.set(root, name, v)
		x.on(t)
	}
	x := begun(t, m, map[string]any{"one": true})
	x.standsAt(t, "a/task", "both/wait") // two is not there yet, which is no trouble
	set(x, "two", false)
	x.standsAt(t, "a/task", "both/wait")
	set(x, "two", true)
	x.standsAt(t, "a/task")

	// One that ends nothing comes each time that its condition becomes true.
	for i, amount := range []float64{500, 2000, 3000, 10, 5000} {
		set(x, "amount", amount)
		if want := []int{0, 1, 1, 1, 2}[i]; len(x.at())-1 != want {
			t.Errorf("after %v it stands at %v", amount, x.at())
		}
	}

	// What a script sets is seen before the process gets to its end.
	x.st.set(root, "finds", true)
	x.do(t, "a", nil, nil)
	if x.isOver(t, "completed"); x.value("stopped") != true {
		t.Errorf("the condition was missed: %v", x.st.Scopes[root].Vars)
	}

	// One that holds from the beginning comes at once.
	x = begun(t, m, map[string]any{"found": 1.0})
	if x.isOver(t, "completed"); x.value("stopped") != true {
		t.Errorf("the condition did not hold: %v", x.st.Scopes[root].Vars)
	}
}

// A condition that makes itself true again does not go round for ever.
func TestAConditionWithoutEndIsStopped(t *testing.T) {
	m := drawn(t, `startEvent:s userTask:u endEvent:e subProcess:a startEvent:a.s scriptTask:a.off scriptTask:a.on endEvent:a.e`, `
		s>u
		u>e
		a.s>a.off
		a.off>a.on
		a.on>a.e`, func(m *Model) {
		m.byID["a"].ByEvent, m.byID["a.s"].KeepsRunning, m.byID["a.s"].Event = true, true, &Event{Kind: kindCondition, When: "vars.on"}
		script(m, "a.off", "vars.on = false")
		script(m, "a.on", "vars.on = true")
	})
	x := begun(t, m, map[string]any{"on": true})
	if !slices.ContainsFunc(x.st.Tokens, func(t *token) bool { return t.For == forRepair }) {
		t.Errorf("it stands at %v", x.at())
	}
}

func TestAnEscalationTellsWhatIsAround(t *testing.T) {
	m := drawn(t, `startEvent:s subProcess:sub startEvent:sub.s intermediateThrowEvent:sub.tell userTask:sub.u endEvent:sub.last endEvent:e
		boundaryEvent:late userTask:chief endEvent:e2 boundaryEvent:any endEvent:e3`, `
		s>sub
		sub.s>sub.tell
		sub.tell>sub.u
		sub.u>sub.last
		sub>e
		late>chief
		chief>e2
		any>e3`, func(m *Model) {
		m.byID["sub.tell"].Event, m.byID["sub.tell"].Inputs = &Event{Kind: kindEscalation, Name: "LATE"}, []Value{{"days", "waited + 1"}}
		m.byID["sub.last"].Event = &Event{Kind: kindEscalation, Name: "OVER"}
		m.byID["late"].AttachedTo, m.byID["late"].KeepsRunning, m.byID["late"].Event = "sub", true, &Event{Kind: kindEscalation, Name: "LATE"}
		m.byID["any"].AttachedTo, m.byID["any"].Event, m.byID["any"].Outputs = "sub", &Event{Kind: kindEscalation}, []Value{{"code", "escalation.code"}}
	})
	x := begun(t, m, map[string]any{"waited": 2.0})
	x.standsAt(t, "chief/task", "sub.u/task", "sub/scope") // the work goes on
	if x.value("days") != 3.0 {
		t.Errorf("the chief is told %v", x.st.Scopes[root].Vars)
	}
	x.do(t, "sub.u", nil, nil)
	x.standsAt(t, "chief/task") // the other one ends the sub-process
	if x.value("code") != "OVER" || len(x.st.Scopes) != 1 {
		t.Errorf("the values are %v, the scopes %v", x.st.Scopes[root].Vars, x.st.Scopes)
	}

	// Nobody has to take it, and it goes as far out as somebody does.
	m = drawn(t, `startEvent:s subProcess:sub startEvent:sub.s intermediateThrowEvent:sub.tell endEvent:sub.e endEvent:last
		subProcess:hear startEvent:hear.s scriptTask:hear.t endEvent:hear.e`, `
		s>sub
		sub.s>sub.tell
		sub.tell>sub.e
		sub>last
		hear.s>hear.t
		hear.t>hear.e`, func(m *Model) {
		m.byID["sub.tell"].Event, m.byID["last"].Event = &Event{Kind: kindEscalation, Name: "A"}, &Event{Kind: kindEscalation, Name: "B"}
		m.byID["hear"].ByEvent, m.byID["hear.s"].KeepsRunning, m.byID["hear.s"].Event = true, true, &Event{Kind: kindEscalation, Name: "A"}
		script(m, "hear.t", "vars.heard = (vars.heard || '') + escalation_")
		m.byID["hear.s"].Outputs = []Value{{"escalation_", "escalation.code"}}
	})
	x = begun(t, m, nil)
	if x.isOver(t, "completed"); x.value("heard") != "A" {
		t.Errorf("heard was %v", x.value("heard"))
	}
}

// calls makes service tasks of elements, to a connection of the same name.
func calls(m *Model, ids ...string) {
	for _, id := range ids {
		m.byID[id].Call = &Call{Connection: id, Method: "POST", Path: "/"}
	}
}

// undone connects a step with what undoes it.
func undone(m *Model, step, event, by string) {
	m.byID[event].AttachedTo, m.byID[event].Event, m.byID[by].Undoes = step, &Event{Kind: kindCompensate}, true
	m.Flows = append(m.Flows, &Flow{ID: event + "_" + by, Kind: flowAssociation, From: event, To: by})
}

func (x *running) logged(action string) (out []string) {
	for _, s := range x.steps {
		if s.action == action {
			out = append(out, s.element)
		}
	}
	return out
}

func TestWhatWasDoneIsUndoneBackwards(t *testing.T) {
	m := drawn(t, `startEvent:s scriptTask:book boundaryEvent:unbook scriptTask:free scriptTask:pay boundaryEvent:unpay serviceTask:refund
		scriptTask:sign boundaryEvent:unsign scriptTask:tear userTask:look exclusiveGateway:x intermediateThrowEvent:back endEvent:e endEvent:all`, `
		s>book
		book>pay
		pay>look
		look>x
		x>back !good
		x>sign
		sign>e
		back>all`, func(m *Model) {
		m.byID["x"].Default = "f6"
		for _, id := range []string{"book", "pay", "sign", "free", "tear"} {
			script(m, id, "vars.did = (vars.did || '') + '"+id+" '")
		}
		undone(m, "book", "unbook", "free")
		undone(m, "pay", "unpay", "refund")
		undone(m, "sign", "unsign", "tear")
		calls(m, "refund")
		m.byID["back"].Event, m.byID["all"].Event = &Event{Kind: kindCompensate, Name: "pay"}, &Event{Kind: kindCompensate}
	})
	x := begun(t, m, nil)
	x.do(t, "look", nil, map[string]any{"good": true})
	x.isOver(t, "completed")
	x = begun(t, m, nil)
	x.do(t, "look", nil, map[string]any{"good": false})
	x.standsAt(t, "back/undo", "refund/call") // it is waited for
	x.do(t, "refund", nil, nil)
	x.isOver(t, "completed")
	// What was not done, and what is undone already, is left alone.
	if got := x.logged("undone"); !slices.Equal(got, []string{"pay", "book"}) || x.value("did") != "book pay free " {
		t.Errorf("undone were %v: %v", got, x.value("did"))
	}
	if len(x.st.Scopes) != 1 {
		t.Errorf("scopes are left: %v", x.st.Scopes)
	}
}

func TestWhatWasDoneInsideIsUndoneWithItsOwnValues(t *testing.T) {
	m := drawn(t, `startEvent:s subProcess:each startEvent:each.s scriptTask:each.pay boundaryEvent:each.un scriptTask:each.back endEvent:each.e userTask:look endEvent:bad
		subProcess:oops startEvent:oops.s intermediateThrowEvent:oops.undo endEvent:oops.e`, `
		s>each
		each.s>each.pay
		each.pay>each.e
		each>look
		look>bad
		oops.s>oops.undo
		oops.undo>oops.e`, func(m *Model) {
		m.byID["each"].Loop = &Loop{Over: "sums", Item: "sum"}
		m.byID["each"].Inputs = []Value{{"receipt", "'r' + sum"}}
		script(m, "each.pay", "vars.paid = (vars.paid || 0) + sum")
		script(m, "each.back", "vars.paid -= sum; vars.returned = (vars.returned || '') + receipt")
		undone(m, "each.pay", "each.un", "each.back")
		m.byID["bad"].Event = &Event{Kind: kindError, Name: "BAD"}
		m.byID["oops"].ByEvent, m.byID["oops.s"].Event = true, &Event{Kind: kindError}
		m.byID["oops.undo"].Event = &Event{Kind: kindCompensate, Name: "each"} // everything in it
	})
	x := begun(t, m, map[string]any{"sums": []any{1.0, 20.0, 300.0}})
	if x.standsAt(t, "look/task"); x.value("paid") != 321.0 {
		t.Fatalf("paid was %v", x.value("paid"))
	}
	x.do(t, "look", nil, nil)
	x.isOver(t, "completed")
	if x.value("paid") != 0.0 || x.value("returned") != "r300r20r1" {
		t.Errorf("returned was %v, and %v is still paid", x.value("returned"), x.value("paid"))
	}
}

func TestATransactionThatIsCancelledUndoesWhatItDid(t *testing.T) {
	m := drawn(t, `startEvent:s subProcess:t startEvent:t.s parallelGateway:t.f scriptTask:t.pay boundaryEvent:t.un scriptTask:t.back userTask:t.slow userTask:t.ok
		exclusiveGateway:t.x endEvent:t.e endEvent:t.e2 endEvent:t.no endEvent:e boundaryEvent:off scriptTask:sorry endEvent:e2`, `
		s>t
		t.s>t.f
		t.f>t.pay
		t.f>t.slow
		t.pay>t.ok
		t.ok>t.x
		t.x>t.e ok
		t.x>t.no
		t.slow>t.e2
		t>e
		off>sorry
		sorry>e2`, func(m *Model) {
		m.byID["t"].Transaction, m.byID["t.x"].Default = true, "f8"
		script(m, "t.pay", "vars.paid = true")
		script(m, "t.back", "if (vars.broken) throw {code: 'BANK'}; vars.paid = false")
		script(m, "sorry", "vars.sorry = !vars.paid")
		undone(m, "t.pay", "t.un", "t.back")
		m.byID["t.no"].Event, m.byID["off"].Event, m.byID["off"].AttachedTo = &Event{Kind: kindCancel}, &Event{Kind: kindCancel}, "t"
	})
	x := begun(t, m, nil)
	x.do(t, "t.ok", nil, map[string]any{"ok": true})
	x.do(t, "t.slow", nil, nil)
	if x.isOver(t, "completed"); x.value("paid") != true || x.value("sorry") != nil {
		t.Errorf("the values are %v", x.st.Scopes[root].Vars)
	}
	x = begun(t, m, nil)
	x.do(t, "t.ok", nil, map[string]any{"ok": false})
	if x.isOver(t, "completed"); x.value("paid") != false || x.value("sorry") != true || len(x.st.Scopes) != 1 {
		t.Errorf("the values are %v, the scopes %v", x.st.Scopes[root].Vars, x.st.Scopes)
	}

	// What cannot be undone waits for somebody, and then goes on.
	x = begun(t, m, map[string]any{"broken": true})
	x.do(t, "t.ok", nil, map[string]any{"ok": false})
	x.standsAt(t, "t.back/repair", "t.no/undo", "t/scope")
	x.st.set(root, "broken", false)
	for _, k := range x.st.Tokens {
		if k.For == forRepair {
			x.again(k)
		}
	}
	x.on(t)
	if x.isOver(t, "completed"); x.value("sorry") != true {
		t.Errorf("the values are %v", x.st.Scopes[root].Vars)
	}
}

// The limits of scripts and of dates hold for the rarer elements as well.
func TestTheRarerElementsKeepToTheLimits(t *testing.T) {
	slow, pattern := "(function () { for (;;) {} })()", "/^(?!-)([A-Za-z]+[ -]?)+$/.test('"+strings.Repeat("a", 60)+"!')"
	stuck := func(x *running, node string) {
		t.Helper()
		if !slices.Contains(x.at(), node+"/repair") {
			t.Errorf("it stands at %v", x.at())
		}
		encode(x.st) // which a date after the year 9999 would not let it
	}
	for _, when := range []string{slow, pattern} {
		began := time.Now()
		rule := drawn(t, "startEvent:s businessRuleTask:r endEvent:e", "s>r\nr>e", func(m *Model) { m.byID["r"].Rules = []Rule{{When: when}, {}} })
		stuck(begun(t, rule, nil), "r")
		loop := drawn(t, "startEvent:s task:r endEvent:e", "s>r\nr>e", func(m *Model) { m.byID["r"].Loop = &Loop{While: when} })
		stuck(begun(t, loop, nil), "r")

		// A condition is looked at once, however often a value changes.
		m := drawn(t, "startEvent:s scriptTask:t userTask:u endEvent:e subProcess:a startEvent:a.s endEvent:a.e", "s>t\nt>u\nu>e\na.s>a.e", func(m *Model) {
			script(m, "t", "vars.n = (vars.n || 0) + 1")
			m.byID["t"].Loop = &Loop{Most: 50}
			m.byID["a"].ByEvent, m.byID["a.s"].Event = true, &Event{Kind: kindCondition, When: when}
		})
		x := begun(t, m, nil)
		x.standsAt(t, "u/task")
		if got := x.logged("condition failed"); len(got) != 1 || !x.st.Waits[0].Over {
			t.Errorf("the condition failed %d times", len(got))
		}
		if took := time.Since(began); took > 10*time.Second {
			t.Errorf("it took %v", took)
		}
	}

	late := drawn(t, "startEvent:s userTask:u endEvent:e subProcess:a startEvent:a.s endEvent:a.e", "s>u\nu>e\na.s>a.e", func(m *Model) {
		m.byID["a"].ByEvent, m.byID["a.s"].KeepsRunning, m.byID["a.s"].Event = true, true, &Event{Kind: kindTimer, Every: "=every"}
	})
	stuck(begun(t, late, map[string]any{"every": "R/P9000Y"}), "s")
	x := begun(t, late, map[string]any{"every": "R/P5000Y"})
	x.standsAt(t, "u/task")
	x.come(t, "a.s", nil)
	if stuck(x, "a"); len(x.st.Waits) != 0 {
		t.Errorf("it is still due: %+v", x.st.Waits[0])
	}
}

// A draft may be anything that the designer or a system sends: it is said what
// is wrong with it, and it is written as a file or refused.
func TestDraftsOfTheRarerElementsMayBeBroken(t *testing.T) {
	for i := range 3 {
		for _, n := range extended(t).Nodes {
			m := extended(t)
			at := m.byID[n.ID]
			switch i {
			case 0:
				at.Event, at.Loop, at.AttachedTo, at.Rules = nil, &Loop{}, "", []Rule{{}}
			case 1:
				at.Parent, at.AttachedTo, at.ByEvent, at.Transaction, at.Undoes = at.ID, at.ID, true, true, true
			case 2:
				at.Event = &Event{Kind: "nothing"}
				m.Nodes = slices.DeleteFunc(m.Nodes, func(o *Node) bool { return o.Parent == n.ID || o.ID == n.AttachedTo })
			}
			m.check()
			m.index().writeBPMN()
		}
	}
}
