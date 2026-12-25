package main

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
)

// everything has one of each that BPMN can say here.
func everything(t *testing.T) *Model {
	t.Helper()
	m := drawn(t, `startEvent:s startEvent:due userTask:ask serviceTask:look exclusiveGateway:x sendTask:tell callActivity:other receiveTask:hear subProcess:sub startEvent:sub.s scriptTask:sub.t endEvent:sub.e
		boundaryEvent:late endEvent:e endEvent:bad`, `
		s>ask
		due>ask
		ask>look
		look>x
		x>tell amount > 5 && name !== "<&>"
		x>other
		tell>hear
		other>hear
		hear>sub
		sub.s>sub.t
		sub.t>sub.e
		sub>e
		late>bad`, func(m *Model) {
		m.Description, m.Type, m.Closed = "Two lines\nof text", "Private", true
		at := m.byID
		at["s"].Fields = []Field{{Name: "amount", Title: "How much", Type: "number", Required: true}}
		at["due"].Event = &Event{Kind: kindTimer, Every: "0 9 * * 1"}
		at["ask"].Task = &Task{Assignee: "=vars.boss", Groups: []string{"clerks", "judges"}, Due: "P3D"}
		at["ask"].Fields = []Field{{Name: "ok", Type: "yes-no"}, {Name: "why", Type: "choice", Options: []string{"a, b", "<c>"}}}
		at["ask"].Loop = &Loop{Over: "people", Item: "who", Sequential: true, Collect: "form.ok", Into: "votes", Until: "votes.length > 3"}
		at["look"].Call = &Call{Connection: "registries", Method: "POST", Path: "=`/data/${id}`", Headers: []Value{{"X-Reason", "'case'"}}, Body: "({\n  \"id\": id\n})", Retries: 3, Timeout: 20}
		at["look"].Outputs = []Value{{"found", "response.body.content"}}
		at["x"].Default = "f6"
		at["tell"].Event, at["tell"].Send = &Event{Kind: kindMessage, Name: "told", Key: "id"}, &Send{"messaging", "/v1/send"}
		at["other"].Calls, at["other"].Inputs = "p2", []Value{{"a", "1 + 1"}}
		at["hear"].Event = &Event{Kind: kindMessage, Name: "told", Key: "id"}
		script(m, "sub.t", "if (a < 1 && b) {\n  vars.c = '\"x\"'\n}")
		at["late"].AttachedTo, at["late"].KeepsRunning, at["late"].Event = "sub", true, &Event{Kind: kindTimer, After: "PT1H"}
		at["bad"].Event = &Event{Kind: kindError, Name: "LATE"}
		m.Nodes = append(m.Nodes, &Node{ID: "pool", Type: "participant", Name: "Office", W: 2000, H: 400}, &Node{ID: "them", Type: "participant", Name: "Bank", Y: 500, W: 2000, H: 60},
			&Node{ID: "l1", Type: "lane", Name: "Clerks", X: 30, W: 1970, H: 400}, &Node{ID: "note", Type: "textAnnotation", Name: "See the law", X: 10, W: 100, H: 30},
			&Node{ID: "file", Type: "dataObjectReference", Name: "File", W: 36, H: 50}, &Node{ID: "store", Type: "dataStoreReference", Name: "Store", W: 50, H: 50})
		m.Flows = append(m.Flows, &Flow{ID: "a1", Kind: flowAssociation, From: "note", To: "ask"}, &Flow{ID: "m1", Kind: flowMessage, From: "tell", To: "them", Name: "Bill"})
		m.Flows[0].Points = [][2]int{{36, 118}, {200, 130}}
	})
	return m
}

// extended has one of each of BPMN's extended elements that run here.
func extended(t *testing.T) *Model {
	t.Helper()
	return drawn(t, `startEvent:s userTask:again intermediateThrowEvent:off intermediateCatchEvent:on businessRuleTask:fee endEvent:e
		boundaryEvent:rich intermediateCatchEvent:ready endEvent:e2 subProcess:sub startEvent:sub.s intermediateThrowEvent:sub.tell endEvent:sub.e boundaryEvent:told endEvent:e3
		subProcess:pay startEvent:pay.s serviceTask:pay.take boundaryEvent:pay.un serviceTask:pay.give exclusiveGateway:pay.x endEvent:pay.e endEvent:pay.no intermediateThrowEvent:pay.back
		boundaryEvent:off_pay endEvent:e4 subProcess:back startEvent:back.s endEvent:back.e subProcess:nag startEvent:nag.s endEvent:nag.e`, `
		s>again
		again>off
		on>fee
		fee>e
		back.s>back.e
		nag.s>nag.e
		ready>sub
		sub.s>sub.tell
		sub.tell>sub.e
		sub>pay
		pay.s>pay.take
		pay.take>pay.x
		pay.x>pay.back again
		pay.x>pay.no !paid
		pay.x>pay.e
		pay.back>pay.e
		off_pay>e4
		told>e3
		rich>ready
		pay>e2`, func(m *Model) {
		at := m.byID
		at["back"].ByEvent, at["back"].Inputs, at["back.s"].Event = true, []Value{{"mine", "1"}}, &Event{Kind: kindMessage, Name: "withdrawn", Key: "id"}
		at["nag"].ByEvent, at["nag.s"].KeepsRunning, at["nag.s"].Event = true, true, &Event{Kind: kindTimer, Every: "R/P1D"}
		at["rich"].AttachedTo, at["rich"].KeepsRunning, at["rich"].Event = "fee", true, &Event{Kind: kindCondition, When: "fee > 100 && why !== \"\""}
		at["ready"].Event = &Event{Kind: kindCondition, When: "paid"}
		at["sub.tell"].Event, at["sub.tell"].Inputs = &Event{Kind: kindEscalation, Name: "LATE"}, []Value{{"days", "3"}}
		at["sub.e"].Event = &Event{Kind: kindEscalation, Name: "VERY_LATE"}
		at["told"].AttachedTo, at["told"].KeepsRunning, at["told"].Event = "sub", true, &Event{Kind: kindEscalation}
		at["pay"].Transaction, at["pay.x"].Default = true, "PAID"
		for _, f := range m.Flows {
			if f.From == "pay.x" && f.Condition == "" {
				f.ID = "PAID"
			}
		}
		at["pay.take"].Call, at["pay.give"].Call = &Call{Connection: "bank", Method: "POST", Path: "/"}, &Call{Connection: "bank", Method: "DELETE", Path: "/"}
		at["pay.un"].AttachedTo, at["pay.un"].Event, at["pay.give"].Undoes = "pay.take", &Event{Kind: kindCompensate}, true
		at["pay.back"].Event, at["pay.no"].Event = &Event{Kind: kindCompensate, Name: "pay.take"}, &Event{Kind: kindCancel}
		at["off_pay"].AttachedTo, at["off_pay"].Event = "pay", &Event{Kind: kindCancel}
		m.Flows = append(m.Flows, &Flow{ID: "u1", Kind: flowAssociation, From: "pay.un", To: "pay.give"})
		m.Description, m.Type, m.Closed = "Rarer", "Public", true
		at["again"].Loop = &Loop{While: "!complete && round < 5", First: true, Most: 9, Collect: "note", Into: "notes"}
		at["off"].Event, at["on"].Event = &Event{Kind: kindLink, Name: "<2>"}, &Event{Kind: kindLink, Name: "<2>"}
		at["fee"].Rules = []Rule{{When: "area < 100 && kind === \"home\"", Set: []Value{{"fee", "0"}, {"why", "'small'"}}}, {When: "area < 500"}, {Set: []Value{{"fee", "area * 10"}}}}
	})
}

func TestAModelComesBackFromBPMN(t *testing.T) {
	for _, m := range []*Model{everything(t), extended(t)} {
		comesBack(t, m)
	}
}

func comesBack(t *testing.T, m *Model) {
	t.Helper()
	file := m.writeBPMN()
	back, err := readBPMN(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("%v\n%s", err, file)
	}
	if faults := back.check(); len(faults) > 0 {
		t.Errorf("it is not valid any more: %v", faults)
	}
	for _, n := range m.Nodes {
		if o := back.byID[n.ID]; o == nil || !reflect.DeepEqual(n, o) {
			t.Errorf("%s: wrote %s and read %s", n.ID, encode(n), encode(o))
		}
	}
	had := map[string]string{}
	for _, f := range back.Flows {
		had[f.ID] = string(encode(f))
	}
	for _, f := range m.Flows {
		if had[f.ID] != string(encode(f)) {
			t.Errorf("%s: wrote %s and read %s", f.ID, encode(f), had[f.ID])
		}
	}
	if len(back.Nodes) != len(m.Nodes) || len(back.Flows) != len(m.Flows) || back.Description != m.Description || back.Type != m.Type || !back.Closed || !back.Executable {
		t.Errorf("read %s", encode(back))
	}
	if file2 := back.writeBPMN(); len(file2) != len(file) {
		t.Errorf("the second file is %d bytes and not %d", len(file2), len(file))
	}
}

const file = `<?xml version="1.0" encoding="UTF-8"?><definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:c="http://camunda.org/schema/1.0/bpmn" id="d">
	<message id="m" name="paid"/><process id="p" isExecutable="true"><startEvent id="s"/><sequenceFlow id="f" sourceRef="s" targetRef="e"/>%<endEvent id="e"/></process></definitions>`

func TestWhatCannotBeRunIsRefused(t *testing.T) {
	read := func(inner string) (*Model, error) {
		return readBPMN(strings.NewReader(strings.Replace(file, "%", inner, 1)))
	}
	if m, err := read(""); err != nil || len(m.check()) > 0 || m.Name != "p" {
		t.Errorf("a file without any names or places: %v %v", err, m.check())
	}
	for inner, want := range map[string]string{

		`<complexGateway id="a"/>`:               "complexGateway",
		`<adHocSubProcess id="a"/>`:              "adHocSubProcess",
		`<transaction id="a" method="##Store"/>`: "##Store",
		`<somethingElse id="a"/>`:                "somethingElse",
		`<choreographyTask id="a"/>`:             "choreographyTask",
		`<eventSubProcess id="a"/>`:              "eventSubProcess",
		`<complexBehaviour id="a"/>`:             "complexBehaviour",
		`<ioSpecificationX id="a"/>`:             "ioSpecificationX",

		`<endEvent id="a"><compensateEventDefinition waitForCompletion="false"/></endEvent>`:              "not waited for",
		`<endEvent id="a"><messageEventDefinition messageRef="m"/><terminateEventDefinition/></endEvent>`: "several kinds",

		`<scriptTask id="a" scriptFormat="groovy"><script>1</script></scriptTask>`: "groovy",
		`<task id="a">`: "XML",
	} {
		if _, err := read(inner); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", inner, err)
		}
	}
	for _, text := range []string{"", "text", "<a/>", `<!DOCTYPE a [<!ENTITY b "c">]><a>&b;</a>`, strings.Repeat("<a>", 200), `<definitions xmlns="` + nsBPMN + `"/>`} {
		if _, err := readBPMN(strings.NewReader(text)); err == nil {
			t.Errorf("%.40q was read", text)
		}
	}
}

func TestFaultsAreNamed(t *testing.T) {
	for want, change := range map[string]func(*Model){
		"no start event":            func(m *Model) { m.Nodes, m.Flows = m.Nodes[2:], m.Flows[2:] },
		"nothing leads to it":       func(m *Model) { m.Nodes = append(m.Nodes, &Node{ID: "z", Type: "task"}) },
		"has a condition":           func(m *Model) { m.byID["x"].Default = "" },
		"which connection":          func(m *Model) { m.byID["look"].Call = nil },
		"the script":                func(m *Model) { m.byID["sub.t"].Script = "if (" },
		"output found":              func(m *Model) { m.byID["look"].Outputs[0].Value = "a b" },
		"not a name for a value":    func(m *Model) { m.byID["look"].Outputs[0].Name = "a-b" },
		"the condition":             func(m *Model) { m.Flows[4].Condition = "amount >" },
		"cross the edge":            func(m *Model) { m.Flows = append(m.Flows, &Flow{ID: "z", From: "sub.t", To: "e"}) },
		"another element's too":     func(m *Model) { m.Nodes[1].ID = "s" },
		"leads from or to nothing":  func(m *Model) { m.Flows[3].To = "nowhere" },
		"has no name":               func(m *Model) { m.byID["hear"].Event.Name = "" },
		"not a duration":            func(m *Model) { m.byID["late"].Event.After = "an hour" },
		"a moment, a duration or":   func(m *Model) { m.byID["late"].Event.At = "2030-01-01" },
		"the error has no code":     func(m *Model) { m.byID["bad"].Event.Name = "" },
		"on the edge":               func(m *Model) { m.byID["late"].AttachedTo = "x" },
		"nothing to choose from":    func(m *Model) { m.byID["ask"].Fields[1].Options = nil },
		"which process it calls":    func(m *Model) { m.byID["other"].Calls = "" },
		"has a name for its item":   func(m *Model) { m.byID["ask"].Loop.Into = "" },
		"one start event":           func(m *Model) { m.byID["sub.s"].Event = &Event{Kind: kindTimer, After: "P1D"} },
		"not executed":              func(m *Model) { m.Executable = false },
		"cannot be run":             func(m *Model) { m.byID["look"].Type = "magicTask" },
		"leads to a start":          func(m *Model) { m.Flows[2].To = "s" },
		"started at a moment or in": func(m *Model) { m.byID["due"].Event = &Event{Kind: kindTimer, After: "PT1M"} },
	} {
		m := everything(t)
		change(m)
		found := false
		for _, f := range m.check() {
			found = found || strings.Contains(f.Message, want)
		}
		if !found {
			t.Errorf("%q is not among %v", want, m.check())
		}
	}
}

func TestFaultsOfExtendedElementsAreNamed(t *testing.T) {
	for want, change := range map[string]func(*Model){
		"no link 3 is caught here": func(m *Model) { m.byID["off"].Event.Name = "3" },
		"the link has no name":     func(m *Model) { m.byID["off"].Event.Name = "" },
		"in two places": func(m *Model) {
			m.Nodes = append(m.Nodes, &Node{ID: "z", Type: "intermediateCatchEvent", Event: &Event{Kind: kindLink, Name: "<2>"}})
		},
		"a link stands in for an arrow":            func(m *Model) { m.Flows = append(m.Flows, &Flow{ID: "z", From: "off", To: "e"}) },
		"for an arrow":                             func(m *Model) { m.Flows = append(m.Flows, &Flow{ID: "z", From: "again", To: "on"}) },
		"or on as long as a condition":             func(m *Model) { m.byID["again"].Loop.Over = "people" },
		"or as long as what it goes on":            func(m *Model) { m.byID["again"].Loop = &Loop{} },
		"it has 1 to 100 rules":                    func(m *Model) { m.byID["fee"].Rules = nil },
		"rule 1 always holds":                      func(m *Model) { m.byID["fee"].Rules[0].When = "" },
		"rule 2: Unexpected":                       func(m *Model) { m.byID["fee"].Rules[1].When = "area <" },
		"rule 3: \"a b\" is not a name":            func(m *Model) { m.byID["fee"].Rules[2].Set[0].Name = "a b" },
		"no arrow leads to an event sub-process":   func(m *Model) { m.Flows = append(m.Flows, &Flow{ID: "z", From: "again", To: "back"}) },
		"which says what starts it":                func(m *Model) { m.byID["back.s"].Event = nil },
		"which waits for nothing":                  func(m *Model) { m.byID["back"].ByEvent = false },
		"no loop and no boundary":                  func(m *Model) { m.byID["back"].Loop = &Loop{Over: "2"} },
		"only a sub-process is started":            func(m *Model) { m.byID["fee"].ByEvent = true },
		"for an event that ends nothing":           func(m *Model) { m.byID["nag.s"].KeepsRunning = false },
		"ends what is around it":                   func(m *Model) { m.byID["nag.s"].Event = &Event{Kind: kindError} },
		"it cannot be for a terminate":             func(m *Model) { m.byID["nag.s"].Event = &Event{Kind: kindTerminate} },
		"which condition it waits for":             func(m *Model) { m.byID["ready"].Event.When = "" },
		"condition: Unexpected":                    func(m *Model) { m.byID["ready"].Event.When = "paid >" },
		"it cannot be for a conditional":           func(m *Model) { m.byID["s"].Event = &Event{Kind: kindCondition, When: "true"} },
		"the escalation has no code":               func(m *Model) { m.byID["sub.tell"].Event.Name = "" },
		"from inside a sub-process":                func(m *Model) { m.byID["told"].AttachedTo = "fee" },
		"by an association, and with nothing else": func(m *Model) { m.Flows = append(m.Flows, &Flow{ID: "z", From: "pay.un", To: "pay.x"}) },
		"connected with one compensation event":    func(m *Model) { m.Flows = m.Flows[:len(m.Flows)-1] },
		"one activity that undoes the step":        func(m *Model) { m.byID["pay.give"].Undoes = false },
		"a step is undone in one way": func(m *Model) {
			m.Nodes = append(m.Nodes, &Node{ID: "z", Type: "boundaryEvent", Parent: "pay", AttachedTo: "pay.take", Event: &Event{Kind: kindCompensate}})
		},
		"fee is not a step here that can be undone": func(m *Model) { m.byID["pay.back"].Event.Name = "fee" },
		"no cancel event on its edge":               func(m *Model) { m.byID["off_pay"].Event = &Event{Kind: kindError} },
		"only a transaction is cancelled":           func(m *Model) { m.byID["pay"].Transaction = false },
		"is a transaction":                          func(m *Model) { m.byID["fee"].Transaction = true },
		"can leave its activity running":            func(m *Model) { m.byID["off_pay"].KeepsRunning = true },
		"a loop has at most 1000 rounds":            func(m *Model) { m.byID["again"].Loop.Most = 1001 },
		"loop: ":                                    func(m *Model) { m.byID["again"].Loop.While = "a b" },
	} {
		m := extended(t)
		change(m)
		found := false
		for _, f := range m.check() {
			found = found || strings.Contains(f.Message, want)
		}
		if !found {
			t.Errorf("%q is not among %v", want, m.check())
		}
	}
}

// The files of GovStack's own tests and of other designers are read as they are.
func TestOtherToolsFiles(t *testing.T) {
	names, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		raw, err := os.ReadFile("testdata/" + name.Name())
		if err != nil {
			t.Fatal(err)
		}
		m, err := readBPMN(bytes.NewReader(raw))
		if err != nil {
			t.Errorf("%s: %v", name.Name(), err)
			continue
		}
		if faults := m.check(); len(faults) > 0 {
			t.Errorf("%s: %v", name.Name(), faults)
		}
	}
}
