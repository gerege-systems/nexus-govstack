package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// state is where an instance stands: its tokens, what they wait for, and the
// values of the process and of each sub-process in it. It is kept as one sealed
// piece, and is changed only by whoever has the instance's row locked.
type state struct {
	Last   int               `json:"last"` // the last number that was given to anything here
	Tokens []*token          `json:"tokens"`
	Scopes map[string]*scope `json:"scopes"`
	Waits  []*wait           `json:"waits"`

	changed bool // since the conditions that are waited for were last looked at
}

// token is a place where the process is.
type token struct {
	ID    string `json:"id"`
	Node  string `json:"node"`
	Scope string `json:"scope"`
	Via   string `json:"via,omitempty"`  // the flow by which it came to a join
	For   string `json:"for,omitempty"`  // why it stands
	Work  string `json:"work,omitempty"` // the task or the job it stands for
	Round bool   `json:"round,omitempty"`
	Loop  *loop  `json:"loop,omitempty"`
	Undo  []done `json:"undo,omitempty"` // what it has still to undo, the first one first
	Error string `json:"error,omitempty"`
}

// Why a token stands.
const (
	forJoin   = "join"
	forWait   = "wait"  // for one of its waits
	forTask   = "task"  // for a person
	forCall   = "call"  // for another system
	forChild  = "child" // for the process it called
	forScope  = "scope" // for what is inside it
	forUndo   = "undo"  // for what undoes a step
	forRepair = "repair"
)

// done is a step that is over and could be undone.
type done struct {
	Node string `json:"node"`
	// In are the sub-processes, over as well, that it was inside of, and Vars
	// the values that they and the rounds of loops had of their own.
	In    []string       `json:"in,omitempty"`
	Vars  map[string]any `json:"vars,omitempty"`
	Scope string         `json:"scope,omitempty"` // that it is undone in
}

type loop struct {
	Items []any `json:"items"`
	Next  int   `json:"next"`
	Done  int   `json:"done"`
	Out   []any `json:"out,omitempty"`
}

// scope holds values. The root has the process's; a sub-process and a round of
// a loop have their own, and see those around them.
type scope struct {
	Parent string         `json:"parent,omitempty"`
	Owner  string         `json:"owner,omitempty"` // the token that waits for it to end
	Vars   map[string]any `json:"vars"`
	Done   []done         `json:"done,omitempty"` // in the order that it was done
}

const root = "0"

// wait is what makes a token go on, or a boundary event happen, or starts an
// event sub-process.
type wait struct {
	ID    string    `json:"id"`
	Token string    `json:"token"`
	Scope string    `json:"scope,omitempty"` // that the event sub-process is in, which no token stands for
	Node  string    `json:"node"`
	Kind  string    `json:"kind"`
	Name  string    `json:"name,omitempty"`
	Key   string    `json:"key,omitempty"`
	Due   time.Time `json:"due,omitzero"`
	Left  int       `json:"left,omitempty"`
	// Of a condition: whether it held when it was last looked at, and whether
	// it could not be. One that went past a limit is left alone from then on.
	Held   bool `json:"held,omitempty"`
	Broken bool `json:"broken,omitempty"`
	Over   bool `json:"over,omitempty"`
}

func (s *state) number() string {
	s.Last++
	return strconv.Itoa(s.Last)
}

func (s *state) token(id string) *token {
	for _, t := range s.Tokens {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (s *state) wait(id string) *wait {
	for _, w := range s.Waits {
		if w.ID == id {
			return w
		}
	}
	return nil
}

// vars are the values that a scope sees.
func (s *state) vars(id string) map[string]any {
	c := s.Scopes[id]
	if c == nil {
		return map[string]any{}
	}
	if c.Parent == "" {
		return clone(c.Vars)
	}
	all := s.vars(c.Parent)
	maps.Copy(all, c.Vars)
	return all
}

// set writes a value where it is, or else as one of the whole process.
func (s *state) set(id, name string, v any) {
	s.changed = true
	for at := id; at != ""; at = s.Scopes[at].Parent {
		c := s.Scopes[at]
		if _, there := c.Vars[name]; there || c.Parent == "" {
			c.Vars[name] = v
			return
		}
	}
}

func (s *state) unset(id, name string) {
	s.changed = true
	for at := id; at != ""; at = s.Scopes[at].Parent {
		if _, there := s.Scopes[at].Vars[name]; there {
			delete(s.Scopes[at].Vars, name)
			return
		}
	}
}

func (s *state) in(id string) (out []*token) {
	for _, t := range s.Tokens {
		if t.Scope == id {
			out = append(out, t)
		}
	}
	return out
}

const (
	maxSteps  = 10_000
	maxRounds = 1000
	maxTokens = 5000
)

// step is a line of the log that comes of running.
type step struct {
	element, action string
	detail          map[string]any
}

// effect is what has to be done outside the state, in the same transaction.
type effect struct {
	kind  string // job, task, drop
	token string
	work  string // the job's or the task's id
	job   any
	node  *Node
}

// running moves an instance until all its tokens stand. It touches nothing but
// the state: what else is to be done is in effects.
type running struct {
	m       *Model
	st      *state
	now     time.Time
	started map[string]any // about the instance, for scripts
	newID   func() string

	queue   []*token
	count   int
	steps   []step
	effects []effect
	ended   string // completed or failed
	error   string
	code    string // of the error that ended it
}

func begin(m *Model) *state {
	return &state{Scopes: map[string]*scope{root: {Vars: map[string]any{}}}, Last: 0}
}

func (x *running) log(element, action string, detail map[string]any) {
	x.steps = append(x.steps, step{element, action, detail})
}

func (x *running) more(extra map[string]any) map[string]any {
	all := map[string]any{"now": x.now.UTC().Format(time.RFC3339), "instance": x.started}
	maps.Copy(all, extra)
	return all
}

func (x *running) eval(text, scope string, extra map[string]any) (any, error) {
	return evaluate(text, x.st.vars(scope), x.more(extra))
}

// spawn puts a new token in an element, which is entered in its turn.
func (x *running) spawn(node, scope string) *token {
	t := &token{ID: x.st.number(), Node: node, Scope: scope}
	x.st.Tokens = append(x.st.Tokens, t)
	x.queue = append(x.queue, t)
	return t
}

func (x *running) again(t *token) {
	t.For, t.Work, t.Error = "", "", ""
	x.queue = append(x.queue, t)
}

// run enters elements until there is nothing more to enter.
func (x *running) run() error {
	for x.ended == "" {
		came, err := x.conditions()
		if err != nil {
			return err
		}
		if x.ended != "" {
			return nil
		}
		if len(x.queue) == 0 {
			if x.count++; came && x.count < maxSteps {
				continue
			}
			if !x.joinInclusive() {
				return nil
			}
			continue
		}
		t := x.queue[0]
		x.queue = x.queue[1:]
		if x.st.token(t.ID) == nil {
			continue
		}
		if x.count++; x.count > maxSteps || len(x.st.Tokens) > maxTokens {
			x.stuck(t, thrown{"TOO_MANY_STEPS", "the process goes round without ever waiting"})
			return nil
		}
		if err := x.enter(t); err != nil {
			if err = x.trouble(t, err); err != nil {
				return err
			}
		}
	}
	return nil
}

// conditions looks whether one that is waited for has become true. Only a value
// that changes makes it so: the clock does not.
func (x *running) conditions() (bool, error) {
	if !x.st.changed {
		return false, nil
	}
	for _, w := range slices.Clone(x.st.Waits) {
		if w.Kind != kindCondition || w.Over || x.st.wait(w.ID) == nil {
			continue
		}
		scope := w.Scope
		if t := x.st.token(w.Token); t != nil {
			scope = t.Scope
		}
		v, err := x.eval(x.m.byID[w.Node].Event.When, scope, nil)
		if e := (thrown{}); errors.As(err, &e) {
			// It may be of a value that is not there yet, and then holds later.
			w.Over = pastLimit(e)
			if !w.Broken || w.Over {
				x.log(w.Node, "condition failed", map[string]any{"code": e.Code})
			}
			w.Broken = true
		} else if err != nil {
			return false, err
		}
		if held := w.Held; truthy(v) != held {
			if w.Held = !held; w.Held {
				return true, x.happened(w, map[string]any{})
			}
		}
	}
	x.st.changed = false
	return false, nil
}

func (x *running) enter(t *token) error {
	n := x.m.byID[t.Node]
	if n == nil {
		return fmt.Errorf("there is no element %s", t.Node)
	}
	x.unwait(t.ID)
	if n.activity() && !t.Round {
		for _, b := range x.m.on[n.ID] {
			if !b.outside() {
				continue
			}
			if err := x.wait(t, b); err != nil {
				return err
			}
		}
		if n.Loop != nil {
			return x.startLoop(t, n)
		}
	}
	if n.Type != "parallelGateway" && n.Type != "inclusiveGateway" {
		x.log(n.ID, "entered", nil)
	}
	if n.leaps() {
		t.Node, t.Via = x.m.landing(n).ID, ""
		x.queue = append(x.queue, t)
		return nil
	}
	switch n.Type {
	case "startEvent":
		if err := x.listen(t.Scope, n.Parent); err != nil {
			return err
		}
	case "scriptTask":
		before := x.st.vars(t.Scope)
		_, after, err := run(scriptOf(n.Script), before, x.more(nil))
		if err != nil {
			return err
		}
		set, gone := changes(before, after)
		for name, v := range set {
			x.st.set(t.Scope, name, v)
		}
		for _, name := range gone {
			x.st.unset(t.Scope, name)
		}
	case "businessRuleTask":
		if err := x.decide(t, n); err != nil {
			return err
		}
	case "userTask":
		return x.ask(t, n)
	case "serviceTask":
		return x.call(t, n)
	case "sendTask", "intermediateThrowEvent":
		if n.event(kindEscalation) {
			if stays, err := x.escalate(t, n); !stays || err != nil {
				return err
			}
			break
		}
		if n.event(kindCompensate) {
			return x.undo(t, n.Event.Name)
		}
		if waits, err := x.send(t, n); waits || err != nil {
			return err
		}
	case "receiveTask", "intermediateCatchEvent":
		if n.event(kindLink) {
			break
		}
		t.For = forWait
		return x.wait(t, n)
	case "callActivity":
		values, err := x.values(n.Inputs, t.Scope, nil)
		if err != nil {
			return err
		}
		t.For, t.Work = forChild, x.newID()
		x.effects = append(x.effects, effect{kind: "job", token: t.ID, work: t.Work, job: startJob{Process: n.Calls, Values: values}, node: n})
		return nil
	case "subProcess":
		values, err := x.values(n.Inputs, t.Scope, nil)
		if err != nil {
			return err
		}
		x.open(t, values, x.m.starts(n.ID)[0].ID)
		return nil
	case "eventBasedGateway":
		t.For = forWait
		for _, f := range x.m.out[n.ID] {
			if err := x.wait(t, x.m.byID[f.To]); err != nil {
				return err
			}
		}
		return nil
	case "parallelGateway":
		if len(x.m.in[n.ID]) > 1 {
			t.For = forJoin
			return x.join(t, n)
		}
	case "inclusiveGateway":
		if len(x.m.in[n.ID]) > 1 {
			t.For = forJoin
			return nil // joinInclusive sees when it can go on
		}
	case "endEvent":
		return x.end(t, n)
	}
	return x.leave(t)
}

// decide takes the values of the first rule that holds, and logs which it was,
// so that a decision can be explained.
func (x *running) decide(t *token, n *Node) error {
	for i, r := range n.Rules {
		if r.When != "" {
			v, err := x.eval(r.When, t.Scope, nil)
			if err != nil {
				return named(err, fmt.Sprintf("rule %d", i+1))
			}
			if !truthy(v) {
				continue
			}
		}
		set, err := x.values(r.Set, t.Scope, nil)
		if err != nil {
			return named(err, fmt.Sprintf("rule %d", i+1))
		}
		x.log(n.ID, "decided", map[string]any{"rule": i + 1})
		for name, v := range set {
			x.st.set(t.Scope, name, v)
		}
		return nil
	}
	return thrown{"NO_RULE", "no rule of " + n.title() + " holds"}
}

// open begins what is inside a token.
func (x *running) open(t *token, values map[string]any, node string) *token {
	t.For = forScope
	id := x.st.number()
	x.st.Scopes[id] = &scope{Parent: t.Scope, Owner: t.ID, Vars: values}
	return x.spawn(node, id)
}

func (x *running) values(all []Value, scope string, extra map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, v := range all {
		value, err := x.eval(v.Value, scope, extra)
		if err != nil {
			return nil, named(err, v.Name)
		}
		out[v.Name] = value
	}
	return out, nil
}

// named says which value an error is about.
func named(err error, name string) error {
	var e thrown
	if errors.As(err, &e) && e.Code == "SCRIPT" {
		return thrown{e.Code, name + ": " + e.Message}
	}
	return err
}

// keep writes what an element answered, as its outputs say.
func (x *running) keep(t *token, n *Node, extra map[string]any, plain map[string]any) error {
	values := plain
	if len(n.Outputs) > 0 {
		var err error
		if values, err = x.values(n.Outputs, t.Scope, extra); err != nil {
			return err
		}
	}
	for name, v := range values {
		x.st.set(t.Scope, name, v)
	}
	return nil
}

// listen waits for whatever starts the event sub-processes in a process or a
// sub-process, for as long as that goes on.
func (x *running) listen(scope, parent string) error {
	x.deafen(scope)
	for _, start := range x.m.eventual(parent) {
		if !start.outside() {
			continue
		}
		if err := x.await(&wait{Scope: scope}, start, scope); err != nil {
			return named(err, start.title())
		}
	}
	return nil
}

func (x *running) deafen(scope string) {
	x.st.Waits = slices.DeleteFunc(x.st.Waits, func(w *wait) bool { return w.Scope == scope })
}

func (x *running) wait(t *token, n *Node) error { return x.await(&wait{Token: t.ID}, n, t.Scope) }

// await adds a wait for the event of an element, with the values of a scope.
func (x *running) await(w *wait, n *Node, scope string) error {
	e := n.Event
	w.ID, w.Node, w.Kind, w.Name = x.st.number(), n.ID, e.Kind, e.Name
	vars := x.st.vars(scope)
	switch {
	case e.Kind == kindTimer && e.Every != "":
		text, err := textual(e.Every, vars)
		if err != nil {
			return err
		}
		if w.Due, w.Left, err = cycle(text, x.now, -1); err != nil {
			return thrown{"TIMER", err.Error()}
		}
	case e.Kind == kindTimer:
		text, err := textual(e.At+e.After, vars)
		if err != nil {
			return err
		}
		if w.Due, err = moment(text, x.now); err != nil {
			return thrown{"TIMER", err.Error()}
		}
	case e.Kind == kindCondition:
		x.st.changed = true // it may hold already
	case e.Kind == kindMessage && e.Key != "":
		v, err := x.eval(e.Key, scope, nil)
		if err != nil {
			return err
		}
		if w.Key = asText(v); w.Key == "" {
			return thrown{"MESSAGE", "the key of what " + n.title() + " waits for is empty"}
		}
	}
	x.st.Waits = append(x.st.Waits, w)
	return nil
}

func (x *running) unwait(token string) {
	x.st.Waits = slices.DeleteFunc(x.st.Waits, func(w *wait) bool { return w.Token == token })
}

// happened is that what was waited for came.
func (x *running) happened(w *wait, values map[string]any) error {
	t, n := x.st.token(w.Token), x.m.byID[w.Node]
	if n != nil && w.Scope != "" {
		return x.outbreak(w.Scope, n, w, map[string]any{"message": values}, values)
	}
	if t == nil || n == nil {
		return fmt.Errorf("wait %s is of nothing", w.ID)
	}
	if n.Type == "boundaryEvent" {
		return x.boundary(t, n, w, map[string]any{"message": values}, values)
	}
	if t.Node != n.ID { // it stood at an event-based gateway
		t.Node = n.ID
		x.log(n.ID, "entered", nil)
	}
	x.unwait(t.ID)
	if err := x.keep(t, n, map[string]any{"message": values}, values); err != nil {
		return x.trouble(t, err)
	}
	return x.leave(t)
}

// boundary is that the event on the edge of an activity came. extra is what its
// outputs see, and plain what is kept when it has none.
func (x *running) boundary(t *token, n *Node, w *wait, extra, plain map[string]any) error {
	b := &token{ID: x.st.number(), Node: n.ID, Scope: t.Scope}
	x.st.Tokens = append(x.st.Tokens, b)
	x.log(n.ID, "entered", nil)
	if !n.KeepsRunning {
		x.remove(t)
		x.log(t.Node, "interrupted", map[string]any{"by": n.ID})
	} else if err := x.renew(w, n, t.Scope); err != nil {
		x.remove(b)
		return x.trouble(t, err)
	}
	if err := x.keep(b, n, extra, plain); err != nil {
		return x.trouble(b, err)
	}
	return x.leave(b)
}

// renew sets when a timer that ended nothing is due next, if it is.
func (x *running) renew(w *wait, n *Node, scope string) error {
	if w.Kind != kindTimer {
		return nil
	}
	over := func() { x.st.Waits = slices.DeleteFunc(x.st.Waits, func(o *wait) bool { return o == w }) }
	if w.Left == 1 || n.Event.Every == "" {
		over()
		return nil
	}
	text, err := textual(n.Event.Every, x.st.vars(scope))
	if err != nil {
		over()
		return err
	}
	due, _, err := cycle(text, w.Due, 1)
	if err != nil {
		over()
		return thrown{"TIMER", err.Error()}
	}
	w.Due = due
	if w.Due.Before(x.now) { // the block was not there for some rounds
		w.Due, _, _ = cycle(text, x.now, 1)
	}
	if w.Left > 0 {
		w.Left--
	}
	return nil
}

// outbreak starts the event sub-process of a start event in a scope. One that
// interrupts ends everything else there, and the scope is over with it.
func (x *running) outbreak(around string, start *Node, w *wait, extra, plain map[string]any) error {
	n := x.m.byID[start.Parent]
	t := &token{ID: x.st.number(), Node: n.ID, Scope: around}
	if !start.KeepsRunning {
		x.clear(around)
		x.log(n.Parent, "interrupted", map[string]any{"by": n.ID})
	}
	x.st.Tokens = append(x.st.Tokens, t)
	x.log(n.ID, "entered", nil)
	if start.KeepsRunning {
		if err := x.renew(w, start, around); err != nil {
			return x.trouble(t, err)
		}
	}
	values, err := x.values(n.Inputs, around, extra)
	if err != nil {
		return x.trouble(t, err)
	}
	t.For = forScope
	id := x.st.number()
	x.st.Scopes[id] = &scope{Parent: around, Owner: t.ID, Vars: values}
	b := &token{ID: x.st.number(), Node: start.ID, Scope: id}
	x.st.Tokens = append(x.st.Tokens, b)
	x.log(start.ID, "entered", nil)
	if err := x.keep(b, start, extra, plain); err != nil {
		return x.trouble(b, err)
	}
	if err := x.listen(id, n.ID); err != nil {
		return x.trouble(b, err)
	}
	return x.leave(b)
}

// remove takes a token away, and everything that was going on for it.
func (x *running) remove(t *token) {
	x.unwait(t.ID)
	if t.Work != "" {
		x.effects = append(x.effects, effect{kind: "drop", token: t.ID, work: t.Work})
	}
	x.st.Tokens = slices.DeleteFunc(x.st.Tokens, func(o *token) bool { return o == t })
	for id, c := range x.st.Scopes {
		if c.Owner == t.ID {
			x.clear(id)
			delete(x.st.Scopes, id)
		}
	}
}

func (x *running) clear(scope string) {
	x.deafen(scope)
	for _, t := range x.st.in(scope) {
		x.remove(t)
	}
}

// leave goes on from an element by its arrows.
func (x *running) leave(t *token) error {
	n := x.m.byID[t.Node]
	x.unwait(t.ID)
	looped := t.Loop != nil
	t.For, t.Work, t.Error, t.Loop, t.Undo = "", "", "", nil, nil
	if n.activity() {
		x.log(n.ID, "left", nil)
	}
	if t.Round {
		x.did(t, n)
		return x.consume(t)
	}
	ways, err := x.ways(t, n)
	if err != nil {
		return x.trouble(t, err)
	}
	if !looped { // each round was noted by itself
		x.did(t, n)
	}
	if len(ways) == 0 {
		return x.consume(t)
	}
	for i, f := range ways {
		to := t
		if i > 0 {
			to = &token{ID: x.st.number(), Scope: t.Scope}
			x.st.Tokens = append(x.st.Tokens, to)
		}
		to.Node, to.Via = f.To, f.ID
		x.queue = append(x.queue, to)
	}
	return nil
}

func (x *running) ways(t *token, n *Node) ([]*Flow, error) {
	var ways []*Flow
	var other *Flow
	for _, f := range x.m.out[n.ID] {
		if f.ID == n.Default {
			other = f
			continue
		}
		if f.Condition != "" {
			v, err := x.eval(f.Condition, t.Scope, nil)
			if err != nil {
				return nil, named(err, "the condition of "+f.ID)
			}
			if !truthy(v) {
				continue
			}
		}
		ways = append(ways, f)
		if n.Type == "exclusiveGateway" {
			break
		}
	}
	if len(ways) == 0 && other != nil {
		ways = append(ways, other)
	}
	if len(ways) == 0 && len(x.m.out[n.ID]) > 0 {
		return nil, thrown{"NO_WAY", "no condition of " + n.title() + " holds, and it has no default flow"}
	}
	return ways, nil
}

// consume ends a token, and with the last one of a scope what it was inside of.
func (x *running) consume(t *token) error {
	scope := t.Scope
	x.remove(t)
	if len(x.st.in(scope)) > 0 {
		return nil
	}
	return x.close(scope)
}

func (x *running) close(id string) error {
	x.deafen(id)
	if id == root {
		x.ended = "completed"
		return nil
	}
	c := x.st.Scopes[id]
	owner := x.st.token(c.Owner)
	if owner == nil {
		return fmt.Errorf("scope %s has no owner", id)
	}
	n := x.m.byID[owner.Node]
	if owner.For == forUndo {
		delete(x.st.Scopes, id)
		return x.undoNext(owner)
	}
	if owner.Loop != nil {
		return x.roundDone(owner, n, id)
	}
	err := x.keepFrom(owner, n, id)
	if err == nil && x.m.undo[n.ID] == nil { // else it is undone as a whole
		x.lift(id, n.ID)
	}
	delete(x.st.Scopes, id)
	if err != nil {
		return x.trouble(owner, err)
	}
	return x.leave(owner)
}

// did notes that a step was done, if there is something to undo it.
func (x *running) did(t *token, n *Node) {
	if x.m.undo[n.ID] != nil {
		c := x.st.Scopes[t.Scope]
		c.Done = append(c.Done, done{Node: n.ID})
	}
}

// lift leaves what was done in a scope that is over to the one around it, with
// the values that it was done with.
func (x *running) lift(id, node string) {
	c := x.st.Scopes[id]
	up := x.st.Scopes[c.Parent]
	for _, d := range c.Done {
		vars := clone(c.Vars)
		maps.Copy(vars, d.Vars)
		d.Vars = vars
		if node != "" {
			d.In = append(slices.Clone(d.In), node)
		}
		up.Done = append(up.Done, d)
	}
}

// undo undoes one step, or every one, that is over in the process or the
// sub-process that a token is in, the last one first. In an event sub-process
// it is as well what is around that.
func (x *running) undo(t *token, only string) error {
	t.Undo = nil
	for at := t.Scope; ; {
		c := x.st.Scopes[at]
		kept := []done{}
		for _, d := range slices.Backward(c.Done) {
			if only != "" && d.Node != only && !slices.Contains(d.In, only) {
				kept = append(kept, d)
				continue
			}
			d.Scope = at
			t.Undo = append(t.Undo, d)
		}
		slices.Reverse(kept)
		c.Done = kept
		parent, is := x.within(at)
		if up := x.m.byID[parent]; !is || up == nil || !up.ByEvent {
			break
		}
		at = c.Parent
	}
	t.For = forUndo
	return x.undoNext(t)
}

func (x *running) undoNext(t *token) error {
	if len(t.Undo) > 0 {
		d := t.Undo[0]
		t.Undo = t.Undo[1:]
		vars := d.Vars
		if vars == nil {
			vars = map[string]any{}
		}
		x.log(d.Node, "undone", nil)
		id := x.st.number()
		x.st.Scopes[id] = &scope{Parent: d.Scope, Owner: t.ID, Vars: vars}
		x.spawn(x.m.undo[d.Node].ID, id)
		return nil
	}
	n := x.m.byID[t.Node]
	switch {
	case n.event(kindCancel):
		return x.cancelled(t)
	case n.Type == "endEvent":
		return x.consume(t)
	}
	return x.leave(t)
}

// cancelled goes on at the edge of the transaction that a token ends, when
// everything that was done in it has been undone.
func (x *running) cancelled(t *token) error {
	at := x.st.token(x.st.Scopes[t.Scope].Owner)
	if at.Round { // its loop has the boundary events
		at = x.st.token(x.st.Scopes[at.Scope].Owner)
	}
	return x.boundary(at, taker(kindCancel, "", x.m.on[at.Node]), &wait{Kind: kindCancel}, nil, nil)
}

// keepFrom writes the outputs of a sub-process, which see its own values.
func (x *running) keepFrom(t *token, n *Node, scope string) error {
	values, err := x.values(n.Outputs, scope, nil)
	if err != nil {
		return err
	}
	for name, v := range values {
		x.st.set(t.Scope, name, v)
	}
	return nil
}

func (x *running) startLoop(t *token, n *Node) error {
	if n.Loop.repeats() {
		x.log(n.ID, "loop", nil)
		t.Loop, t.For = &loop{Out: []any{}}, forScope
		if n.Loop.First {
			if on, err := x.goesOn(t, n, t.Scope); err != nil {
				return err
			} else if !on {
				return x.loopDone(t, n)
			}
		}
		x.round(t, n)
		return nil
	}
	over, err := x.eval(n.Loop.Over, t.Scope, nil)
	if err != nil {
		return named(err, "the loop")
	}
	l := &loop{Out: []any{}}
	switch v := over.(type) {
	case []any:
		l.Items = v
	case float64:
		if v < 0 || v > maxRounds || v != float64(int(v)) {
			return thrown{"LOOP", fmt.Sprintf("%v is not how many times something is done", v)}
		}
		l.Items = make([]any, int(v))
		for i := range l.Items {
			l.Items[i] = float64(i + 1)
		}
	default:
		return thrown{"LOOP", "what the loop goes over is neither a list nor a number"}
	}
	if len(l.Items) > maxRounds {
		return thrown{"LOOP", fmt.Sprintf("the loop has more than %d rounds", maxRounds)}
	}
	x.log(n.ID, "loop", map[string]any{"rounds": len(l.Items)})
	t.Loop, t.For = l, forScope
	if len(l.Items) == 0 {
		return x.loopDone(t, n)
	}
	for l.Next < len(l.Items) {
		x.round(t, n)
		if n.Loop.Sequential {
			break
		}
	}
	return nil
}

// goesOn is whether a loop that has a condition has one more round.
func (x *running) goesOn(t *token, n *Node, scope string) (bool, error) {
	l := t.Loop
	if n.Loop.Most > 0 && l.Done >= n.Loop.Most {
		return false, nil
	}
	if n.Loop.While != "" {
		v, err := x.eval(n.Loop.While, scope, map[string]any{"done": l.Done, "collected": l.Out})
		if err != nil || !truthy(v) {
			return false, named(err, "as long as what the loop goes on")
		}
	}
	if l.Done >= maxRounds {
		return false, thrown{"LOOP", fmt.Sprintf("the loop has more than %d rounds", maxRounds)}
	}
	return true, nil
}

func (x *running) round(t *token, n *Node) {
	values := map[string]any{"round": float64(t.Loop.Next + 1)}
	if n.Loop.Item != "" {
		values[n.Loop.Item] = t.Loop.Items[t.Loop.Next]
	}
	t.Loop.Next++
	x.open(t, values, n.ID).Round = true
}

func (x *running) roundDone(t *token, n *Node, id string) error {
	l := t.Loop
	l.Done++
	if n.Loop.Collect != "" {
		v, err := x.eval(n.Loop.Collect, id, nil)
		if err != nil {
			return x.trouble(t, named(err, "what the loop collects"))
		}
		l.Out = append(l.Out, v)
	}
	over := l.Done == len(l.Items)
	if n.Loop.repeats() {
		on, err := x.goesOn(t, n, id)
		if err != nil {
			return x.trouble(t, err)
		}
		over = !on
	}
	if n.Loop.Until != "" && !over {
		v, err := x.eval(n.Loop.Until, id, map[string]any{"done": l.Done, "collected": l.Out})
		if err != nil {
			return x.trouble(t, named(err, "when the loop ends"))
		}
		over = truthy(v)
	}
	x.lift(id, "")
	delete(x.st.Scopes, id)
	if over {
		return x.loopDone(t, n)
	}
	if n.Loop.Sequential || n.Loop.repeats() {
		x.round(t, n)
	}
	return nil
}

func (x *running) loopDone(t *token, n *Node) error {
	for id, c := range x.st.Scopes { // rounds that need not end any more
		if c.Owner == t.ID {
			x.clear(id)
			delete(x.st.Scopes, id)
		}
	}
	if n.Loop.Into != "" {
		x.st.set(t.Scope, n.Loop.Into, t.Loop.Out)
	}
	return x.leave(t)
}

// join goes on when a token has come by every arrow.
func (x *running) join(t *token, n *Node) error {
	first := map[string]*token{}
	for _, o := range x.st.in(t.Scope) {
		if o.Node == n.ID && o.For == forJoin && first[o.Via] == nil {
			first[o.Via] = o
		}
	}
	if len(first) < len(x.m.in[n.ID]) {
		return nil
	}
	x.log(n.ID, "entered", nil)
	return x.merge(t, first)
}

// merge makes one token of several that came to a gateway.
func (x *running) merge(t *token, all map[string]*token) error {
	for _, o := range all {
		if o != t {
			x.remove(o)
		}
	}
	return x.leave(t)
}

// joinInclusive finds an inclusive gateway to which nothing more can come, and
// goes on from it. A token elsewhere holds it up when it could still come by an
// arrow by which none has, and not as well by one by which one has.
func (x *running) joinInclusive() bool {
	for _, t := range x.st.Tokens {
		n := x.m.byID[t.Node]
		if t.For != forJoin || n.Type != "inclusiveGateway" {
			continue
		}
		here := map[string]*token{}
		for _, o := range x.st.in(t.Scope) {
			if o.Node == n.ID && o.For == forJoin && here[o.Via] == nil {
				here[o.Via] = o
			}
		}
		if here[t.Via] != t {
			continue
		}
		held := false
		for _, o := range x.st.in(t.Scope) {
			if o.Node == n.ID && o.For == forJoin {
				continue
			}
			free, taken := false, false
			for via := range x.m.reaches(o.Node, n.ID) {
				if here[via] == nil {
					free = true
				} else {
					taken = true
				}
			}
			if free && !taken {
				held = true
				break
			}
		}
		if held {
			continue
		}
		x.log(n.ID, "entered", nil)
		if err := x.merge(t, here); err != nil {
			x.stuck(t, err)
		}
		return true
	}
	return false
}

// reaches are the arrows into a gateway by which something could come from an
// element, without passing through the gateway.
func (m *Model) reaches(from, gateway string) map[string]bool {
	found, seen, open := map[string]bool{}, map[string]bool{from: true}, []string{from}
	for len(open) > 0 {
		at := open[0]
		open = open[1:]
		out := slices.Clone(m.out[at])
		for _, b := range m.on[at] {
			out = append(out, m.out[b.ID]...)
		}
		if n := m.byID[at]; n != nil && n.leaps() {
			out = append(out, m.out[m.landing(n).ID]...)
		}
		for _, f := range out {
			if f.To == gateway {
				found[f.ID] = true
			} else if !seen[f.To] {
				seen[f.To] = true
				open = append(open, f.To)
			}
		}
	}
	return found
}

func (x *running) end(t *token, n *Node) error {
	switch {
	case n.event(kindError):
		return thrown{n.Event.Name, ""}
	case n.event(kindEscalation):
		if stays, err := x.escalate(t, n); !stays || err != nil {
			return err
		}
	case n.event(kindCompensate):
		return x.undo(t, n.Event.Name)
	case n.event(kindCancel):
		x.deafen(t.Scope)
		for _, o := range x.st.in(t.Scope) {
			if o != t {
				x.remove(o)
			}
		}
		return x.undo(t, "")
	case n.event(kindTerminate):
		scope := t.Scope
		x.clear(scope)
		return x.close(scope)
	case n.Event != nil:
		if waits, err := x.send(t, n); waits || err != nil {
			return err
		}
	}
	return x.consume(t)
}

// send sends the message or the signal of an element, and reports whether the
// token waits until another system has taken it.
func (x *running) send(t *token, n *Node) (bool, error) {
	if n.Event == nil {
		return false, nil
	}
	values, err := x.values(n.Inputs, t.Scope, nil)
	if err != nil {
		return false, err
	}
	if n.event(kindSignal) {
		x.effects = append(x.effects, effect{kind: "job", work: x.newID(), job: signalJob{Name: n.Event.Name, Values: values}, node: n})
		return false, nil
	}
	key := ""
	if n.Event.Key != "" {
		v, err := x.eval(n.Event.Key, t.Scope, nil)
		if err != nil {
			return false, err
		}
		key = asText(v)
	}
	m := messageJob{Name: n.Event.Name, Key: key, Values: values}
	if n.Send == nil || n.Send.Connection == "" {
		x.effects = append(x.effects, effect{kind: "job", work: x.newID(), job: m, node: n})
		return false, nil
	}
	t.For, t.Work = forCall, x.newID()
	x.effects = append(x.effects, effect{kind: "job", token: t.ID, work: t.Work, node: n,
		job: callJob{Connection: n.Send.Connection, Method: "POST", Path: n.Send.Path, Body: map[string]any{"name": m.Name, "key": m.Key, "values": m.Values}, HasBody: true, Retries: 10, Timeout: 30}})
	return true, nil
}

func (x *running) call(t *token, n *Node) error {
	c := n.Call
	vars := x.st.vars(t.Scope)
	path, err := textual(c.Path, vars)
	if err != nil {
		return named(err, "the path")
	}
	job := callJob{Connection: c.Connection, Method: c.Method, Path: path, Headers: map[string]string{}, Retries: c.Retries, Timeout: c.Timeout}
	if job.Timeout == 0 {
		job.Timeout = 30
	}
	for _, h := range c.Headers {
		v, err := x.eval(h.Value, t.Scope, nil)
		if err != nil {
			return named(err, h.Name)
		}
		job.Headers[h.Name] = asText(v)
	}
	if c.Body != "" {
		if job.Body, err = x.eval(c.Body, t.Scope, nil); err != nil {
			return named(err, "the body")
		}
		job.HasBody = true
	}
	t.For, t.Work = forCall, x.newID()
	x.effects = append(x.effects, effect{kind: "job", token: t.ID, work: t.Work, job: job, node: n})
	return nil
}

func (x *running) ask(t *token, n *Node) error {
	task := n.Task
	if task == nil {
		task = &Task{}
	}
	vars := x.st.vars(t.Scope)
	assignee, err := textual(task.Assignee, vars)
	if err != nil {
		return named(err, "the assignee")
	}
	groups := task.Groups
	if lane := x.m.laneOf(n); len(groups) == 0 && assignee == "" && lane != "" {
		groups = []string{lane}
	}
	a := taskJob{Name: n.title(), Assignee: assignee, Groups: groups, Fields: n.Fields, Values: map[string]any{}}
	if task.Due != "" {
		text, err := textual(task.Due, vars)
		if err != nil {
			return named(err, "when it is due")
		}
		due, err := moment(text, x.now)
		if err != nil {
			return thrown{"TIMER", err.Error()}
		}
		a.Due = &due
	}
	if a.Shows, err = x.values(n.Inputs, t.Scope, nil); err != nil {
		return err
	}
	for _, f := range n.Fields {
		if v, there := vars[f.Name]; there {
			a.Values[f.Name] = v
		}
	}
	t.For, t.Work = forTask, x.newID()
	x.effects = append(x.effects, effect{kind: "task", token: t.ID, work: t.Work, job: a, node: n})
	return nil
}

// answered is that the task, the call or the process that a token stood for is
// done.
func (x *running) answered(t *token, extra, plain map[string]any) error {
	n := x.m.byID[t.Node]
	t.Work = ""
	if err := x.keep(t, n, extra, plain); err != nil {
		return x.trouble(t, err)
	}
	if n.Type == "endEvent" {
		return x.consume(t)
	}
	return x.leave(t)
}

// within is the sub-process that a scope is the inside of, "" for the process.
// It is nothing for a round of a loop, which is the activity once more.
func (x *running) within(scope string) (parent string, is bool) {
	if scope == root {
		return "", true
	}
	owner := x.st.token(x.st.Scopes[scope].Owner)
	if owner == nil || owner.Loop != nil || owner.For == forUndo {
		return "", false
	}
	return owner.Node, true
}

// taker is the event of these that takes a code: the one that names it, or else
// one that takes any.
func taker(kind, code string, all []*Node) *Node {
	var found *Node
	for _, n := range all {
		if n.event(kind) && n.Event.Name == code {
			return n
		}
		if n.event(kind) && n.Event.Name == "" {
			found = n
		}
	}
	return found
}

// takers looks for what takes an error or an escalation with a code: a boundary event of what
// the token stands in, then an event sub-process beside it, then the same around
// everything it is inside of. at is where it was found.
func (x *running) takers(t *token, kind, code string) (at *token, found *Node) {
	for at = t; at != nil; at = x.st.token(x.st.Scopes[at.Scope].Owner) {
		if !at.Round { // its loop has the boundary events
			if found = taker(kind, code, x.m.on[at.Node]); found != nil {
				return at, found
			}
		}
		// What goes wrong in an event sub-process is not for those beside it.
		if parent, is := x.within(at.Scope); is && !x.m.byID[at.Node].ByEvent {
			if found = taker(kind, code, x.m.eventual(parent)); found != nil {
				return at, found
			}
		}
	}
	return nil, nil
}

func (x *running) take(at *token, taker *Node, kind string, extra, plain map[string]any) error {
	if taker.Type == "boundaryEvent" {
		return x.boundary(at, taker, &wait{Kind: kind}, extra, plain)
	}
	return x.outbreak(at.Scope, taker, &wait{Kind: kind}, extra, plain)
}

// escalate tells what is around a token that somebody else should know. That is
// no error: without anybody to take it, or with one that ends nothing, the token
// goes on. It reports whether the token is still there.
func (x *running) escalate(t *token, n *Node) (bool, error) {
	values, err := x.values(n.Inputs, t.Scope, nil)
	if err != nil {
		return true, err
	}
	at, found := x.takers(t, kindEscalation, n.Event.Name)
	x.log(n.ID, "escalated", map[string]any{"code": n.Event.Name})
	if found == nil {
		return true, nil
	}
	extra := map[string]any{"message": values, "escalation": map[string]any{"code": n.Event.Name}}
	err = x.take(at, found, kindEscalation, extra, values)
	return x.st.token(t.ID) != nil, err
}

// trouble gives an error to whatever takes it. Without that an error that the
// process throws at its end ends it, and any other waits for somebody to repair
// it.
func (x *running) trouble(t *token, err error) error {
	var e thrown
	if !errors.As(err, &e) {
		return err
	}
	if at, found := x.takers(t, kindError, e.Code); found != nil {
		x.log(at.Node, "error", map[string]any{"code": e.Code})
		values := map[string]any{"error": map[string]any{"code": e.Code, "message": e.Message}}
		return x.take(at, found, kindError, values, values)
	}
	if x.m.byID[t.Node].Type == "endEvent" && x.m.byID[t.Node].event(kindError) {
		x.log(t.Node, "error", map[string]any{"code": e.Code})
		x.clear(root)
		x.ended, x.error, x.code = "failed", e.Error(), e.Code
		return nil
	}
	x.stuck(t, err)
	return nil
}

// stuck leaves a token where something went wrong. Somebody sees to it, and has
// it tried again.
func (x *running) stuck(t *token, err error) {
	x.unwait(t.ID)
	for id, c := range x.st.Scopes {
		if c.Owner == t.ID {
			x.clear(id)
			delete(x.st.Scopes, id)
		}
	}
	if t.Work != "" {
		x.effects = append(x.effects, effect{kind: "drop", token: t.ID, work: t.Work})
	}
	t.For, t.Work, t.Error, t.Loop, t.Undo = forRepair, "", cut(strings.TrimSpace(err.Error()), 500), nil, nil
	var e thrown
	errors.As(err, &e)
	x.log(t.Node, "failed", map[string]any{"code": e.Code})
}
