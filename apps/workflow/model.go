package main

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

// Model is a process as it was drawn: what the designer edits, what BPMN XML is
// read into and written from, and what the engine runs.
type Model struct {
	Key         string  `json:"key"`
	Name        string  `json:"name"`
	Description string  `json:"description,omitempty"`
	Type        string  `json:"type,omitempty"` // None, Private or Public
	Executable  bool    `json:"isExecutable"`
	Closed      bool    `json:"isClosed,omitempty"`
	Nodes       []*Node `json:"nodes"`
	Flows       []*Flow `json:"flows"`

	byID map[string]*Node
	out  map[string][]*Flow // sequence flows only
	in   map[string][]*Flow
	on   map[string][]*Node // boundary events of an activity
	undo map[string]*Node   // what undoes an activity, by the activity's id
}

// Node is an element with a place in the diagram. Type is its name in BPMN.
type Node struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Name   string `json:"name,omitempty"`
	Parent string `json:"parent,omitempty"` // the sub-process it is in
	X      int    `json:"x"`
	Y      int    `json:"y"`
	W      int    `json:"w,omitempty"`
	H      int    `json:"h,omitempty"`

	Event        *Event `json:"event,omitempty"`
	AttachedTo   string `json:"attachedTo,omitempty"`
	KeepsRunning bool   `json:"keepsRunning,omitempty"` // a boundary event that does not end its activity, or a start that does not end what is around its event sub-process
	ByEvent      bool   `json:"byEvent,omitempty"`      // a sub-process that an event starts, and no arrow
	Transaction  bool   `json:"transaction,omitempty"`  // a sub-process that undoes what it did when it is cancelled
	Undoes       bool   `json:"undoes,omitempty"`       // an activity that is there to undo another
	Default      string `json:"default,omitempty"`      // the flow taken when no condition holds

	Script  string  `json:"script,omitempty"`
	Call    *Call   `json:"call,omitempty"`
	Send    *Send   `json:"send,omitempty"`
	Task    *Task   `json:"task,omitempty"`
	Fields  []Field `json:"fields,omitempty"` // of a user task's form, or of what a start needs
	Calls   string  `json:"calls,omitempty"`  // the process of a call activity
	Inputs  []Value `json:"inputs,omitempty"`
	Outputs []Value `json:"outputs,omitempty"`
	Rules   []Rule  `json:"rules,omitempty"` // of a business rule task
	Loop    *Loop   `json:"loop,omitempty"`
}

// Event is what an event waits for or does.
type Event struct {
	Kind string `json:"kind"`           // one of those below
	Name string `json:"name,omitempty"` // of the message, the signal or the link; the code of an error or an escalation, "" for any; the id of the activity to undo, "" for all
	Key  string `json:"key,omitempty"`  // an expression that says which of several waiting instances
	// One of these of a timer. A text that begins with = is an expression.
	At    string `json:"at,omitempty"`    // a moment
	After string `json:"after,omitempty"` // a duration, PT15M
	Every string `json:"every,omitempty"` // R3/PT10M, or a cron line
	When  string `json:"when,omitempty"`  // the expression that has to become true
}

// Call is an HTTP request to a connection.
type Call struct {
	Connection string  `json:"connection"`
	Method     string  `json:"method"`
	Path       string  `json:"path"`
	Headers    []Value `json:"headers,omitempty"`
	Body       string  `json:"body,omitempty"` // an expression
	Retries    int     `json:"retries,omitempty"`
	Timeout    int     `json:"timeout,omitempty"` // seconds
}

// Send says where a message goes. Without a connection it is for this engine.
type Send struct {
	Connection string `json:"connection,omitempty"`
	Path       string `json:"path,omitempty"`
}

type Task struct {
	Assignee string   `json:"assignee,omitempty"`
	Groups   []string `json:"groups,omitempty"`
	Due      string   `json:"due,omitempty"`
}

type Field struct {
	Name     string   `json:"name"`
	Title    string   `json:"title,omitempty"`
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// Value gives a name the value of an expression.
type Value struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Rule is a row of a decision table: the first one that holds gives its values.
type Rule struct {
	When string  `json:"when,omitempty"` // an expression; without one it always holds
	Set  []Value `json:"set,omitempty"`
}

// Loop runs an activity once for every item of a list, or as long as a
// condition holds.
type Loop struct {
	Over       string `json:"over"` // an expression: a list, or how many times
	Item       string `json:"item,omitempty"`
	Sequential bool   `json:"sequential,omitempty"`
	Collect    string `json:"collect,omitempty"` // an expression, of each round
	Into       string `json:"into,omitempty"`
	Until      string `json:"until,omitempty"`
	// Instead of a list: a condition, looked at after each round and with First
	// before it too, and how many rounds there are at most.
	While string `json:"while,omitempty"`
	First bool   `json:"first,omitempty"`
	Most  int    `json:"most,omitempty"`
}

// repeats reports whether the loop goes over no list.
func (l *Loop) repeats() bool { return l.Over == "" && (l.While != "" || l.Most > 0) }

// Flow is an arrow. Kind is "" for a sequence flow, association, or message
// between pools.
type Flow struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind,omitempty"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Name      string   `json:"name,omitempty"`
	Condition string   `json:"condition,omitempty"`
	Points    [][2]int `json:"points,omitempty"`
}

const (
	kindTimer      = "timer"
	kindMessage    = "message"
	kindSignal     = "signal"
	kindError      = "error"
	kindTerminate  = "terminate"
	kindLink       = "link"
	kindCondition  = "conditional"
	kindEscalation = "escalation"
	kindCompensate = "compensate"
	kindCancel     = "cancel"

	flowAssociation = "association"
	flowMessage     = "message"
)

// What the elements are. Those that are only drawn have no token.
var (
	activities = []string{"task", "manualTask", "userTask", "serviceTask", "scriptTask", "businessRuleTask", "sendTask", "receiveTask", "subProcess", "callActivity"}
	events     = []string{"startEvent", "endEvent", "intermediateCatchEvent", "intermediateThrowEvent", "boundaryEvent"}
	gateways   = []string{"exclusiveGateway", "inclusiveGateway", "parallelGateway", "eventBasedGateway"}
	drawings   = []string{"textAnnotation", "dataObjectReference", "dataStoreReference", "group", "lane", "participant"}

	fieldTypes = []string{"text", "number", "yes-no", "date", "choice"}
)

func (n *Node) activity() bool { return slices.Contains(activities, n.Type) }
func (n *Node) drawn() bool    { return slices.Contains(drawings, n.Type) }

func (n *Node) event(kind string) bool { return n.Event != nil && n.Event.Kind == kind }

// receives reports whether a token stands in the element until something comes.
func (n *Node) receives() bool {
	return n.Type == "receiveTask" || n.Type == "intermediateCatchEvent" && !n.event(kindLink)
}

// leaps reports whether the element goes on at the link of its name, and not by
// an arrow.
func (n *Node) leaps() bool { return n.Type == "intermediateThrowEvent" && n.event(kindLink) }

// landing is where a link goes on: the event that catches its name in the same
// process or sub-process.
func (m *Model) landing(from *Node) *Node {
	for _, n := range m.Nodes {
		if n.Type == "intermediateCatchEvent" && n.event(kindLink) && n.Parent == from.Parent && n.Event.Name == from.Event.Name {
			return n
		}
	}
	return nil
}

// outside reports whether what the event is about comes while something stands
// and waits. The rest comes from inside of what the event is on.
func (n *Node) outside() bool {
	return n.event(kindTimer) || n.event(kindMessage) || n.event(kindSignal) || n.event(kindCondition)
}

// title is how people know the element.
func (n *Node) title() string {
	if n.Name != "" {
		return n.Name
	}
	return n.ID
}

func (m *Model) index() *Model {
	m.byID, m.out, m.in, m.on, m.undo = map[string]*Node{}, map[string][]*Flow{}, map[string][]*Flow{}, map[string][]*Node{}, map[string]*Node{}
	for _, n := range m.Nodes {
		m.byID[n.ID] = n
		if n.AttachedTo != "" {
			m.on[n.AttachedTo] = append(m.on[n.AttachedTo], n)
		}
	}
	for _, f := range m.Flows {
		if f.Kind == "" {
			m.out[f.From] = append(m.out[f.From], f)
			m.in[f.To] = append(m.in[f.To], f)
		}
	}
	for _, f := range m.Flows {
		if event, by := m.undoes(f); event != nil {
			m.undo[event.AttachedTo] = by
		}
	}
	return m
}

// undoes is, of an association between them, the compensation event of an
// activity and what undoes that. Other tools draw it either way round.
func (m *Model) undoes(f *Flow) (event, by *Node) {
	a, b := m.byID[f.From], m.byID[f.To]
	if f.Kind != flowAssociation || a == nil || b == nil {
		return nil, nil
	}
	if b.Type == "boundaryEvent" {
		a, b = b, a
	}
	if a.Type == "boundaryEvent" && a.event(kindCompensate) && b.Undoes {
		return a, b
	}
	return nil, nil
}

// starts are the start events of the process, or of a sub-process.
func (m *Model) starts(parent string) []*Node {
	var out []*Node
	for _, n := range m.Nodes {
		if n.Type == "startEvent" && n.Parent == parent {
			out = append(out, n)
		}
	}
	return out
}

// eventual are the start events of the event sub-processes in the process, or in
// a sub-process.
func (m *Model) eventual(parent string) []*Node {
	var out []*Node
	for _, n := range m.Nodes {
		if n.ByEvent && n.Parent == parent {
			out = append(out, m.starts(n.ID)...)
		}
	}
	return out
}

// startsByEvent reports whether an element is the start of an event sub-process.
func (m *Model) startsByEvent(n *Node) bool {
	up := m.byID[n.Parent]
	return n.Type == "startEvent" && up != nil && up.ByEvent
}

// plainStart is where the process begins when somebody asks for it.
func (m *Model) plainStart(parent string) *Node {
	for _, n := range m.starts(parent) {
		if n.Event == nil {
			return n
		}
	}
	return nil
}

// laneOf is the lane that an element is drawn in, "" when it is in none.
func (m *Model) laneOf(n *Node) string {
	for n.Parent != "" && m.byID[n.Parent] != nil {
		n = m.byID[n.Parent]
	}
	for _, l := range m.Nodes {
		if x, y := n.X+n.W/2, n.Y+n.H/2; l.Type == "lane" && x >= l.X && x <= l.X+l.W && y >= l.Y && y <= l.Y+l.H {
			return l.Name
		}
	}
	return ""
}

// Fault is something that keeps a process from being published.
type Fault struct {
	Element string `json:"element,omitempty"`
	Message string `json:"message"`
}

var (
	processKey  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,99}$`)
	elementID   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,199}$`)
	valueName   = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{N}_$]{0,99}$`)
	headerName  = regexp.MustCompile(`^[A-Za-z0-9-]{1,100}$`)
	callMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
)

const (
	maxElements = 1000
	maxRules    = 100
)

// check says what is wrong with a model that is to be run.
func (m *Model) check() []Fault {
	faults := []Fault{}
	say := func(element, format string, a ...any) {
		faults = append(faults, Fault{element, fmt.Sprintf(format, a...)})
	}
	if !processKey.MatchString(m.Key) {
		say("", "the key is Latin letters, digits, dots, hyphens and underscores")
	}
	if strings.TrimSpace(m.Name) == "" {
		say("", "the process has no name")
	}
	if m.Type != "" && !slices.Contains([]string{"None", "Private", "Public"}, m.Type) {
		say("", "the type is None, Private or Public")
	}
	if !m.Executable {
		say("", "the process is marked as one that is not executed")
	}
	if len(m.Nodes)+len(m.Flows) > maxElements {
		say("", "a process has at most %d elements", maxElements)
		return faults
	}
	if faults = append(faults, m.checkIDs()...); len(faults) > 0 {
		return faults
	}
	m.index()
	if len(m.starts("")) == 0 {
		say("", "the process has no start event")
	}
	for _, f := range m.Flows {
		m.checkFlow(f, say)
	}
	for _, n := range m.Nodes {
		if !n.drawn() {
			m.checkNode(n, say)
		}
	}
	return faults
}

// checkIDs says which elements cannot be told apart by their ids.
func (m *Model) checkIDs() []Fault {
	faults, seen := []Fault{}, map[string]bool{}
	check := func(id string) {
		if !elementID.MatchString(id) || seen[id] {
			faults = append(faults, Fault{id, "its id is not valid, or is another element's too"})
		}
		seen[id] = true
	}
	for _, n := range m.Nodes {
		if n == nil {
			n = &Node{}
		}
		check(n.ID)
	}
	for _, f := range m.Flows {
		if f == nil {
			f = &Flow{}
		}
		check(f.ID)
	}
	return faults
}

type sayer func(element, format string, a ...any)

func (m *Model) checkFlow(f *Flow, say sayer) {
	from, to := m.byID[f.From], m.byID[f.To]
	switch {
	case from == nil || to == nil:
		if f.Kind != flowMessage {
			say(f.ID, "an arrow leads from or to nothing")
		}
		return
	case f.Kind != "":
		return
	case from.drawn() || to.drawn():
		say(f.ID, "a sequence flow connects events, activities and gateways")
	case from.ByEvent || to.ByEvent:
		say(f.ID, "no arrow leads to an event sub-process, or out of one")
	case from.Undoes || to.Undoes || from.Type == "boundaryEvent" && from.event(kindCompensate):
		say(f.ID, "what undoes a step is connected with its compensation event by an association, and with nothing else")
	case from.Parent != to.Parent:
		say(f.ID, "a sequence flow does not cross the edge of a sub-process")
	case to.Type == "startEvent" || to.Type == "boundaryEvent":
		say(f.ID, "nothing leads to a start or a boundary event")
	case from.Type == "endEvent":
		say(f.ID, "nothing leads out of an end event")
	case from.leaps() || to.Type == "intermediateCatchEvent" && to.event(kindLink):
		say(f.ID, "a link stands in for an arrow: none leads out of where it is thrown, or to where it is caught")
	}
	if f.Condition != "" {
		if err := compiles(f.Condition); err != nil {
			say(f.ID, "the condition: %v", err)
		}
		if from.Type == "parallelGateway" || from.Type == "eventBasedGateway" {
			say(f.ID, "conditions are for exclusive and inclusive gateways and activities")
		}
	}
}

func (m *Model) checkNode(n *Node, say sayer) {
	out, in := m.out[n.ID], m.in[n.ID]
	bad := func(format string, a ...any) { say(n.ID, "%s: %s", n.title(), fmt.Sprintf(format, a...)) }
	expression := func(what, text string) {
		if text != "" {
			if err := compiles(text); err != nil {
				bad("%s: %v", what, err)
			}
		}
	}
	// textOr is a text, or an expression when it begins with =.
	textOr := func(what, text string, ok func(string) error) {
		if e, is := strings.CutPrefix(text, "="); is {
			expression(what, e)
		} else if text != "" && ok != nil {
			if err := ok(text); err != nil {
				bad("%s: %v", what, err)
			}
		}
	}
	values := func(what string, all []Value) {
		for _, v := range all {
			if !valueName.MatchString(v.Name) {
				bad("%s: %q is not a name for a value", what, v.Name)
			}
			if v.Value == "" {
				bad("%s: %s has no expression", what, v.Name)
			}
			expression(what+" "+v.Name, v.Value)
		}
	}
	isEvent, isGateway := slices.Contains(events, n.Type), slices.Contains(gateways, n.Type)
	if !n.activity() && !isEvent && !isGateway {
		bad("%s cannot be run", n.Type)
		return
	}
	if n.Parent != "" && (m.byID[n.Parent] == nil || m.byID[n.Parent].Type != "subProcess") {
		bad("it is in a sub-process that is not there")
		return
	}
	for up, i := n, 0; up.Parent != ""; i++ {
		if up = m.byID[up.Parent]; up == nil || i > 50 {
			bad("sub-processes are too deep in each other")
			return
		}
	}
	caught := n.Type == "intermediateCatchEvent" && n.event(kindLink)
	if len(in) == 0 && n.Type != "startEvent" && n.Type != "boundaryEvent" && !caught && !n.ByEvent && !n.Undoes {
		bad("nothing leads to it")
	}
	if len(out) == 0 && (n.Type == "startEvent" || n.Type == "boundaryEvent" && !n.event(kindCompensate) || isGateway || caught) {
		bad("nothing leads out of it")
	}
	if n.Undoes {
		used := 0
		for _, f := range m.Flows {
			if event, by := m.undoes(f); by == n && event.Parent == n.Parent {
				used++
			}
		}
		if !n.activity() || n.ByEvent || used != 1 {
			bad("what undoes a step is an activity, connected with one compensation event beside it")
		}
	}
	if n.Default != "" && !slices.ContainsFunc(out, func(f *Flow) bool { return f.ID == n.Default }) {
		bad("the default flow is not one of its own")
	}
	values("input", n.Inputs)
	values("output", n.Outputs)

	switch n.Type {
	case "exclusiveGateway", "inclusiveGateway":
		for _, f := range out {
			if len(out) > 1 && f.Condition == "" && f.ID != n.Default {
				bad("each way out has a condition, but for the default one")
				break
			}
		}
	case "eventBasedGateway":
		for _, f := range out {
			if to := m.byID[f.To]; to != nil && (!to.receives() || len(m.in[to.ID]) != 1) {
				bad("it leads only to events that are waited for, and to nothing that others lead to")
			}
		}
	case "scriptTask":
		if strings.TrimSpace(n.Script) == "" {
			bad("it has no script")
		} else if err := compilesScript(n.Script); err != nil {
			bad("the script: %v", err)
		}
	case "serviceTask":
		c := n.Call
		if c == nil || c.Connection == "" {
			bad("it does not say which connection it calls")
			break
		}
		if !slices.Contains(callMethods, c.Method) {
			bad("the method is one of %s", strings.Join(callMethods, ", "))
		}
		if !strings.HasPrefix(c.Path, "/") && !strings.HasPrefix(c.Path, "=") {
			bad("the path begins with /, or with = when it is an expression")
		}
		textOr("path", c.Path, nil)
		expression("body", c.Body)
		if c.Retries < 0 || c.Retries > 20 || c.Timeout < 0 || c.Timeout > 60 {
			bad("it is tried at most 20 times, for at most 60 seconds each")
		}
		for _, h := range c.Headers {
			if !headerName.MatchString(h.Name) {
				bad("%q is not a header", h.Name)
			}
			expression("header "+h.Name, h.Value)
		}
	case "businessRuleTask":
		if len(n.Rules) == 0 || len(n.Rules) > maxRules {
			bad("it has 1 to %d rules", maxRules)
		}
		for i, r := range n.Rules {
			expression(fmt.Sprintf("rule %d", i+1), r.When)
			values(fmt.Sprintf("rule %d", i+1), r.Set)
			if r.When == "" && i < len(n.Rules)-1 {
				bad("rule %d always holds, so those after it never do", i+1)
			}
		}
	case "callActivity":
		if !processKey.MatchString(n.Calls) {
			bad("it does not say which process it calls")
		}
	case "userTask":
		if n.Task != nil {
			textOr("assignee", n.Task.Assignee, nil)
			textOr("due", n.Task.Due, func(s string) error { _, err := moment(s, time.Now()); return err })
		}
	case "subProcess":
		s := m.starts(n.ID)
		switch {
		case !n.ByEvent && (len(s) != 1 || s[0].Event != nil):
			bad("it has one start event, which waits for nothing")
		case n.ByEvent && (len(s) != 1 || s[0].Event == nil):
			bad("it has one start event, which says what starts it")
		case n.ByEvent && (n.Loop != nil || len(m.on[n.ID]) > 0):
			bad("an event sub-process has no loop and no boundary events")
		}
	}
	if n.ByEvent && n.Type != "subProcess" {
		bad("only a sub-process is started by an event")
	}
	if n.Transaction && (n.Type != "subProcess" || n.ByEvent) {
		bad("only a sub-process that arrows lead to is a transaction")
	}

	names := []string{}
	for _, f := range n.Fields {
		switch {
		case !valueName.MatchString(f.Name) || slices.Contains(names, f.Name):
			bad("%q is not a name for a field, or is there twice", f.Name)
		case !slices.Contains(fieldTypes, f.Type):
			bad("%s: its type is one of %s", f.Name, strings.Join(fieldTypes, ", "))
		case f.Type == "choice" && len(f.Options) == 0:
			bad("%s has nothing to choose from", f.Name)
		}
		names = append(names, f.Name)
	}
	if l := n.Loop; l != nil {
		if !n.activity() || l.Over == "" && !l.repeats() {
			bad("a loop is for an activity, and says what it goes over, or as long as what it goes on")
		}
		if l.Over != "" && (l.While != "" || l.First || l.Most != 0) || l.repeats() && (l.Item != "" || l.Sequential || l.Until != "") {
			bad("a loop goes over a list, or on as long as a condition holds, and not both")
		}
		if l.Most < 0 || l.Most > maxRounds {
			bad("a loop has at most %d rounds", maxRounds)
		}
		expression("loop", l.Over)
		expression("loop", l.Collect)
		expression("loop", l.Until)
		expression("loop", l.While)
		if l.Item != "" && !valueName.MatchString(l.Item) || (l.Collect == "") != (l.Into == "") || l.Into != "" && !valueName.MatchString(l.Into) {
			bad("a loop has a name for its item, and for what it collects")
		}
	}
	if isEvent || n.Type == "sendTask" || n.Type == "receiveTask" {
		m.checkEvent(n, bad, expression, textOr)
	}
}

func (m *Model) checkEvent(n *Node, bad func(string, ...any), expression func(string, string), textOr func(string, string, func(string) error)) {
	allowed := map[string][]string{
		"startEvent":             {"", kindTimer, kindMessage, kindSignal},
		"endEvent":               {"", kindMessage, kindSignal, kindError, kindTerminate, kindEscalation, kindCompensate, kindCancel},
		"intermediateCatchEvent": {kindTimer, kindMessage, kindSignal, kindCondition, kindLink},
		"intermediateThrowEvent": {"", kindMessage, kindSignal, kindLink, kindEscalation, kindCompensate},
		"boundaryEvent":          {kindTimer, kindMessage, kindSignal, kindCondition, kindError, kindEscalation, kindCompensate, kindCancel},
		"sendTask":               {kindMessage},
		"receiveTask":            {kindMessage},
	}[n.Type]
	inside := m.startsByEvent(n)
	if inside {
		allowed = []string{kindTimer, kindMessage, kindSignal, kindCondition, kindError, kindEscalation}
	}
	e := n.Event
	if e == nil {
		e = &Event{}
	}
	if !slices.Contains(allowed, e.Kind) {
		if e.Kind == "" {
			bad("it does not say what it waits for or sends")
		} else {
			bad("it cannot be for a %s", e.Kind)
		}
		return
	}
	if n.Type == "boundaryEvent" {
		if to := m.byID[n.AttachedTo]; to == nil || !to.activity() || to.Parent != n.Parent {
			bad("it is on the edge of an activity")
		}
		if n.KeepsRunning && (e.Kind == kindError || e.Kind == kindCancel || e.Kind == kindCompensate) {
			bad("only a timer, a message, a signal, a condition or an escalation can leave its activity running")
		}
		if to := m.byID[n.AttachedTo]; e.Kind == kindEscalation && to != nil && to.Type != "subProcess" {
			bad("an escalation comes from inside a sub-process")
		}
	}
	if inside && n.KeepsRunning && e.Kind == kindError {
		bad("an error always ends what is around it")
	}
	expression("key", e.Key)
	switch e.Kind {
	case kindMessage, kindSignal:
		if e.Name == "" {
			bad("the %s has no name", e.Kind)
		}
	case kindCondition:
		if e.When == "" {
			bad("it does not say which condition it waits for")
		}
		expression("condition", e.When)
	case kindLink:
		switch to := m.landing(n); {
		case e.Name == "":
			bad("the link has no name")
		case to == nil:
			bad("no link %s is caught here", e.Name)
		case n.Type == "intermediateCatchEvent" && to != n:
			bad("the link %s is caught in two places", e.Name)
		}
	case kindCompensate:
		m.checkCompensation(n, bad)
	case kindCancel:
		if n.Type == "endEvent" {
			up := m.byID[n.Parent]
			if up == nil || !up.Transaction {
				bad("only a transaction is cancelled")
			} else if !slices.ContainsFunc(m.on[up.ID], func(b *Node) bool { return b.event(kindCancel) }) {
				bad("%s has no cancel event on its edge, where it goes on", up.title())
			}
		} else if to := m.byID[n.AttachedTo]; to != nil && !to.Transaction {
			bad("only a transaction is cancelled")
		}
	case kindError, kindEscalation:
		if (n.Type == "endEvent" || n.Type == "intermediateThrowEvent") && e.Name == "" {
			bad("the %s has no code", e.Kind)
		}
	case kindTimer:
		given := 0
		for _, text := range []string{e.At, e.After, e.Every} {
			if text != "" {
				given++
			}
		}
		if given != 1 {
			bad("a timer has a moment, a duration or a cycle")
			return
		}
		textOr("moment", e.At, func(s string) error { _, err := moment(s, time.Now()); return err })
		textOr("duration", e.After, func(s string) error { _, err := duration(s); return err })
		textOr("cycle", e.Every, func(s string) error { _, _, err := cycle(s, time.Now(), -1); return err })
		if e.Every != "" && (n.Type == "intermediateCatchEvent" || (n.Type == "boundaryEvent" || inside) && !n.KeepsRunning) {
			bad("a cycle is for the start of a process, or for an event that ends nothing")
		}
		if n.Type == "startEvent" && !inside && (strings.HasPrefix(e.At, "=") || strings.HasPrefix(e.Every, "=") || e.After != "") {
			bad("a process is started at a moment or in a cycle, as a text")
		}
	}
	if n.Send != nil && n.Send.Connection != "" && !strings.HasPrefix(n.Send.Path, "/") {
		bad("the path of the connection begins with /")
	}
}

func (m *Model) checkCompensation(n *Node, bad func(string, ...any)) {
	if n.Type == "boundaryEvent" {
		used := 0
		for _, f := range m.Flows {
			if event, _ := m.undoes(f); event == n {
				used++
			}
		}
		if used != 1 {
			bad("it is connected with the one activity that undoes the step")
		}
		others := 0
		for _, b := range m.on[n.AttachedTo] {
			if b.event(kindCompensate) {
				others++
			}
		}
		if others > 1 {
			bad("a step is undone in one way")
		}
		return
	}
	if n.Event.Name == "" {
		return
	}
	// What it undoes is beside it, or beside the event sub-process that it is in.
	what := m.byID[n.Event.Name]
	for parent := n.Parent; what != nil; {
		if what.Parent == parent && (m.undo[what.ID] != nil || what.Type == "subProcess" && !what.ByEvent) {
			return
		}
		up := m.byID[parent]
		if up == nil || !up.ByEvent {
			break
		}
		parent = up.Parent
	}
	bad("%s is not a step here that can be undone", n.Event.Name)
}

var isoDuration = regexp.MustCompile(`^P(?:(\d{1,4})Y)?(?:(\d{1,4})M)?(?:(\d{1,4})W)?(?:(\d{1,5})D)?(?:T(?:(\d{1,6})H)?(?:(\d{1,6})M)?(?:(\d{1,8})S)?)?$`)

// span is a duration as ISO 8601 has it: a month is not so many hours.
type span struct {
	years, months, days int
	rest                time.Duration
}

func (s span) from(t time.Time) time.Time { return t.AddDate(s.years, s.months, s.days).Add(s.rest) }

func duration(text string) (span, error) {
	parts := isoDuration.FindStringSubmatch(strings.TrimSpace(text))
	if parts == nil || strings.HasSuffix(text, "T") || strings.Join(parts[1:], "") == "" {
		return span{}, fmt.Errorf("%q is not a duration like P3D or PT15M", text)
	}
	n := make([]int, 8)
	for i := 1; i < 8; i++ {
		_, _ = fmt.Sscan(parts[i], &n[i])
	}
	return span{n[1], n[2], n[3]*7 + n[4], time.Duration(n[5])*time.Hour + time.Duration(n[6])*time.Minute + time.Duration(n[7])*time.Second}, nil
}

// zone is that of dates without one, and of cron lines.
var zone = time.UTC

// written says whether a time can be written as JSON, here and in UTC as well:
// that ends with the year 9999.
func written(t time.Time) error {
	for _, t := range []time.Time{t, t.UTC(), t.Local()} {
		if t.Year() < 0 || t.Year() > 9999 {
			return errors.New("the moment is not between the years 0 and 9999")
		}
	}
	return nil
}

// moment is a date, a time, or a duration from now.
func moment(text string, now time.Time) (time.Time, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "P") {
		s, err := duration(text)
		if err == nil {
			err = written(s.from(now))
		}
		return s.from(now), err
	}
	for _, form := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(form, text, zone); err == nil {
			return t, written(t)
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a moment like 2026-12-31T09:00:00+08:00", text)
}

// cycle is when something that repeats is due next, and how often after that:
// -1 is without end. left is how often it still was; -1 at first.
func cycle(text string, after time.Time, left int) (time.Time, int, error) {
	text = strings.TrimSpace(text)
	if count, interval, ok := strings.Cut(strings.TrimPrefix(text, "R"), "/"); ok && strings.HasPrefix(text, "R") {
		s, err := duration(interval)
		if err != nil {
			return time.Time{}, 0, err
		}
		if s.from(after).Sub(after) < 10*time.Second {
			return time.Time{}, 0, fmt.Errorf("%q is more often than every 10 seconds", text)
		}
		if left < 0 && count != "" {
			if _, err := fmt.Sscan(count, &left); err != nil || left < 1 {
				return time.Time{}, 0, fmt.Errorf("%q does not say how often", text)
			}
		}
		return s.from(after), left, written(s.from(after))
	}
	schedule, err := cron.ParseStandard(text)
	if err != nil || strings.HasPrefix(text, "@every") || strings.Contains(text, "TZ=") {
		return time.Time{}, 0, fmt.Errorf("%q is not a cycle like R/PT1H or 0 9 * * 1-5", text)
	}
	next := schedule.Next(after.In(zone))
	if next.IsZero() {
		return next, 0, fmt.Errorf("%q never comes", text)
	}
	return next, -1, nil
}
