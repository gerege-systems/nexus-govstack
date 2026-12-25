package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	nsBPMN = "http://www.omg.org/spec/BPMN/20100524/MODEL"
	nsDI   = "http://www.omg.org/spec/BPMN/20100524/DI"
	nsDC   = "http://www.omg.org/spec/DD/20100524/DC"
	nsDD   = "http://www.omg.org/spec/DD/20100524/DI"
	// nsOwn is of what BPMN leaves to whoever runs the process: which address a
	// service task calls, what a form asks.
	nsOwn = "https://github.com/govstack-mn/nexus-govstack/bpmn"
)

// element is a piece of XML.
type element struct {
	space, name string
	attrs       map[string]string
	text        string
	kids        []*element
}

func parseXML(from io.Reader) (*element, error) {
	d := xml.NewDecoder(from)
	d.CharsetReader = func(charset string, in io.Reader) (io.Reader, error) {
		return nil, fmt.Errorf("the file is in %s and not in UTF-8", charset)
	}
	var root *element
	var open []*element
	count := 0
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.Directive:
			return nil, errors.New("a document type is not taken")
		case xml.StartElement:
			if count++; count > 50*maxElements || len(open) > 100 {
				return nil, errors.New("there is too much in it")
			}
			e := &element{space: t.Name.Space, name: t.Name.Local, attrs: map[string]string{}}
			for _, a := range t.Attr {
				if a.Name.Space != "xmlns" {
					e.attrs[a.Name.Local] = a.Value
				}
			}
			if len(open) == 0 {
				if root != nil {
					return nil, errors.New("it has two roots")
				}
				root = e
			} else {
				up := open[len(open)-1]
				up.kids = append(up.kids, e)
			}
			open = append(open, e)
		case xml.EndElement:
			open = open[:len(open)-1]
		case xml.CharData:
			if len(open) > 0 {
				open[len(open)-1].text += string(t)
			}
		}
	}
	if root == nil {
		return nil, errors.New("it is empty")
	}
	return root, nil
}

func (e *element) all(space, name string) (out []*element) {
	if e != nil {
		for _, k := range e.kids {
			if k.space == space && k.name == name {
				out = append(out, k)
			}
		}
	}
	return out
}

func (e *element) one(space, name string) *element {
	if all := e.all(space, name); len(all) > 0 {
		return all[0]
	}
	return nil
}

func (e *element) inner(space, name string) string {
	if k := e.one(space, name); k != nil {
		return strings.TrimSpace(k.text)
	}
	return ""
}

func (e *element) attr(name string) string {
	if e == nil {
		return ""
	}
	return e.attrs[name]
}

// local takes the prefix from a name: bpmn:Message_1.
func local(name string) string { return name[strings.LastIndex(name, ":")+1:] }

type reading struct {
	m       *Model
	names   map[string]string // of messages, signals, errors and escalations, by id
	shapes  map[string][4]int
	edges   map[string][][2]int
	byEvent map[string]bool // whether a sub-process is started by an event
	unknown []string
}

// readBPMN reads the one process of a BPMN 2.0 file.
func readBPMN(from io.Reader) (*Model, error) {
	root, err := parseXML(from)
	if err != nil {
		return nil, errors.New("this is not XML that can be read: " + err.Error())
	}
	if root.space != nsBPMN || root.name != "definitions" {
		return nil, errors.New("this is not a BPMN 2.0 file: its root is definitions of " + nsBPMN)
	}
	var process *element
	for _, p := range root.all(nsBPMN, "process") {
		if len(p.kids) == 0 {
			continue
		}
		if process != nil {
			return nil, errors.New("the file has several processes: publish each by itself, and let them send messages")
		}
		process = p
	}
	if process == nil {
		return nil, errors.New("the file has no process with anything in it")
	}
	r := reading{m: &Model{Key: process.attr("id"), Name: process.attr("name"), Type: process.attr("processType"), Executable: process.attr("isExecutable") == "true",
		Closed: process.attr("isClosed") == "true", Description: process.inner(nsBPMN, "documentation"), Nodes: []*Node{}, Flows: []*Flow{}},
		names: map[string]string{}, shapes: map[string][4]int{}, edges: map[string][][2]int{}, byEvent: map[string]bool{}}
	for _, e := range root.kids {
		switch e.name {
		case "message", "signal":
			r.names[e.attr("id")] = e.attr("name")
		case kindError, kindEscalation:
			r.names[e.attr("id")] = e.attr(e.name + "Code")
			if e.attr(e.name+"Code") == "" {
				r.names[e.attr("id")] = e.attr("name")
			}
		case "BPMNDiagram":
			r.places(e)
		}
	}
	for _, c := range root.all(nsBPMN, "collaboration") {
		for _, p := range c.all(nsBPMN, "participant") {
			r.add(&Node{ID: p.attr("id"), Type: "participant", Name: p.attr("name")})
			if local(p.attr("processRef")) == process.attr("id") && r.m.Name == "" {
				r.m.Name = p.attr("name")
			}
		}
		for _, f := range c.all(nsBPMN, "messageFlow") {
			r.flow(f, flowMessage)
		}
		r.artifacts(c, "")
	}
	if r.m.Name == "" {
		r.m.Name = r.m.Key
	}
	r.inside(process, "")
	if len(r.unknown) > 0 {
		slices.Sort(r.unknown)
		return nil, errors.New("this engine does not run: " + strings.Join(slices.Compact(r.unknown), ", "))
	}
	return r.m, nil
}

func number(text string) int {
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.Abs(f) > 1e6 {
		return 0
	}
	return int(math.Round(f))
}

func (r *reading) places(diagram *element) {
	for _, plane := range diagram.all(nsDI, "BPMNPlane") {
		for _, s := range plane.all(nsDI, "BPMNShape") {
			if b := s.one(nsDC, "Bounds"); b != nil {
				r.shapes[local(s.attr("bpmnElement"))] = [4]int{number(b.attr("x")), number(b.attr("y")), number(b.attr("width")), number(b.attr("height"))}
			}
		}
		for _, e := range plane.all(nsDI, "BPMNEdge") {
			points := [][2]int{}
			for _, p := range e.all(nsDD, "waypoint") {
				points = append(points, [2]int{number(p.attr("x")), number(p.attr("y"))})
			}
			r.edges[local(e.attr("bpmnElement"))] = points
		}
	}
}

func (r *reading) add(n *Node) {
	if s, ok := r.shapes[n.ID]; ok {
		n.X, n.Y, n.W, n.H = s[0], s[1], s[2], s[3]
	}
	r.m.Nodes = append(r.m.Nodes, n)
}

func (r *reading) flow(e *element, kind string) *Flow {
	f := &Flow{ID: e.attr("id"), Kind: kind, From: local(e.attr("sourceRef")), To: local(e.attr("targetRef")), Name: e.attr("name"), Points: r.edges[e.attr("id")]}
	if kind == "" {
		f.Condition = e.inner(nsBPMN, "conditionExpression")
	}
	r.m.Flows = append(r.m.Flows, f)
	return f
}

func (r *reading) artifacts(e *element, parent string) {
	for _, k := range e.kids {
		switch k.name {
		case "textAnnotation":
			r.add(&Node{ID: k.attr("id"), Type: k.name, Name: k.inner(nsBPMN, "text"), Parent: parent})
		case "group":
			r.add(&Node{ID: k.attr("id"), Type: k.name, Parent: parent})
		case "association":
			r.flow(k, flowAssociation)
		}
	}
}

func (r *reading) lanes(set *element) {
	for _, l := range set.all(nsBPMN, "lane") {
		r.add(&Node{ID: l.attr("id"), Type: "lane", Name: l.attr("name")})
		if inner := l.one(nsBPMN, "childLaneSet"); inner != nil {
			r.lanes(inner)
		}
	}
}

func (r *reading) inside(e *element, parent string) {
	r.artifacts(e, parent)
	for _, k := range e.kids {
		if k.space != nsBPMN {
			continue
		}
		switch k.name {
		case "documentation", "extensionElements", "incoming", "outgoing", "ioSpecification", "property", "dataObject", "textAnnotation", "group", "association",
			"multiInstanceLoopCharacteristics", "standardLoopCharacteristics", "dataInputAssociation", "dataOutputAssociation", "resourceRole", "potentialOwner", "humanPerformer":
		case "laneSet":
			r.lanes(k)
		case "sequenceFlow":
			r.flow(k, "")
		case "dataObjectReference", "dataStoreReference":
			r.add(&Node{ID: k.attr("id"), Type: k.name, Name: k.attr("name"), Parent: parent})
		default:

			if k.name != "transaction" && !slices.Contains(activities, k.name) && !slices.Contains(events, k.name) && !slices.Contains(gateways, k.name) {
				r.unknown = append(r.unknown, k.name)
				continue
			}
			r.node(k, parent)
		}
	}
}

func (r *reading) node(e *element, parent string) {
	n := &Node{ID: e.attr("id"), Type: e.name, Name: e.attr("name"), Parent: parent, AttachedTo: local(e.attr("attachedToRef")), KeepsRunning: e.attr("cancelActivity") == "false" || e.attr("isInterrupting") == "false" && r.byEvent[parent], ByEvent: e.attr("triggeredByEvent") == "true",
		Default: local(e.attr("default")), Script: strings.TrimSpace(e.inner(nsBPMN, "script")), Calls: local(e.attr("calledElement"))}
	n.Undoes = e.attr("isForCompensation") == "true"
	if e.name == "transaction" {
		n.Type, n.Transaction = "subProcess", true
		if method := e.attr("method"); method != "" && method != "##Compensate" {
			r.unknown = append(r.unknown, "a transaction by "+method)
		}
	}
	own := e.one(nsBPMN, "extensionElements")
	r.add(n)
	for _, k := range e.kids {
		kind, is := strings.CutSuffix(k.name, "EventDefinition")
		if !is || k.space != nsBPMN {
			continue
		}
		if n.Event != nil {
			r.unknown = append(r.unknown, "an event of several kinds")
		}
		n.Event = &Event{Kind: kind}
		switch kind {
		case kindTimer:
			n.Event.At, n.Event.After, n.Event.Every = k.inner(nsBPMN, "timeDate"), k.inner(nsBPMN, "timeDuration"), k.inner(nsBPMN, "timeCycle")
		case kindMessage, kindSignal, kindError, kindEscalation:
			n.Event.Name = r.names[local(k.attr(kind+"Ref"))]
		case kindLink:
			n.Event.Name = k.attr("name")
		case kindCondition:
			n.Event.When = k.inner(nsBPMN, "condition")
		case kindCompensate:
			n.Event.Name = local(k.attr("activityRef"))
			if k.attr("waitForCompletion") == "false" {
				r.unknown = append(r.unknown, "a compensation that is not waited for")
			}
		case kindTerminate, kindCancel:
		default:
			r.unknown = append(r.unknown, k.name)
		}
	}
	if e.name == "sendTask" || e.name == "receiveTask" {
		n.Event = &Event{Kind: kindMessage, Name: r.names[local(e.attr("messageRef"))]}
	}

	if e.name == "scriptTask" {
		if format := strings.ToLower(e.attr("scriptFormat")); format != "" && !strings.Contains(format, "javascript") && !strings.Contains(format, "ecmascript") {
			r.unknown = append(r.unknown, "a script in "+format)
		}
	}
	if l := e.one(nsBPMN, "multiInstanceLoopCharacteristics"); l != nil {
		n.Loop = &Loop{Over: l.inner(nsBPMN, "loopCardinality"), Sequential: l.attr("isSequential") == "true", Until: l.inner(nsBPMN, "completionCondition")}
		if o := own.one(nsOwn, "loop"); o != nil {
			if o.attr("over") != "" {
				n.Loop.Over = o.attr("over")
			}
			n.Loop.Item, n.Loop.Collect, n.Loop.Into = o.attr("item"), o.attr("collect"), o.attr("into")
		}
	}
	if l := e.one(nsBPMN, "standardLoopCharacteristics"); l != nil {
		n.Loop = &Loop{While: l.inner(nsBPMN, "loopCondition"), First: l.attr("testBefore") == "true", Most: number(l.attr("loopMaximum"))}
		if o := own.one(nsOwn, "loop"); o != nil {
			n.Loop.Collect, n.Loop.Into = o.attr("collect"), o.attr("into")
		}
	}
	r.ours(own, n)
	if n.Type == "subProcess" {
		r.byEvent[n.ID] = n.ByEvent
		r.inside(e, n.ID)
	}
}

func valuesOf(own *element, name string) (out []Value) {
	for _, v := range own.all(nsOwn, name) {
		out = append(out, Value{v.attr("name"), v.attr("value")})
	}
	return out
}

func (r *reading) ours(own *element, n *Node) {
	if own == nil {
		return
	}
	n.Inputs, n.Outputs = valuesOf(own, "input"), valuesOf(own, "output")
	for _, u := range own.all(nsOwn, "rule") {
		n.Rules = append(n.Rules, Rule{When: u.attr("when"), Set: valuesOf(u, "set")})
	}
	if c := own.one(nsOwn, "call"); c != nil {
		n.Call = &Call{Connection: c.attr("connection"), Method: c.attr("method"), Path: c.attr("path"), Headers: valuesOf(c, "header"), Body: c.inner(nsOwn, "body"),
			Retries: number(c.attr("retries")), Timeout: number(c.attr("timeout"))}
	}
	if s := own.one(nsOwn, "send"); s != nil {
		n.Send = &Send{s.attr("connection"), s.attr("path")}
	}
	if k := own.one(nsOwn, "key"); k != nil && n.Event != nil {
		n.Event.Key = strings.TrimSpace(k.text)
	}
	if t := own.one(nsOwn, "task"); t != nil {
		n.Task = &Task{Assignee: t.attr("assignee"), Groups: list(t.attr("groups")), Due: t.attr("due")}
	}
	for _, f := range own.all(nsOwn, "field") {
		field := Field{Name: f.attr("name"), Title: f.attr("title"), Type: f.attr("type"), Required: f.attr("required") == "true"}
		for _, o := range f.all(nsOwn, "option") {
			field.Options = append(field.Options, o.text)
		}
		n.Fields = append(n.Fields, field)
	}
}

func list(text string) (out []string) {
	for part := range strings.SplitSeq(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// writer writes XML with two spaces for each level.
type writer struct {
	bytes.Buffer
	open []string
}

func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// tag writes an element; pairs are its attributes, of which empty ones are left
// out.
func (w *writer) tag(name, end string, pairs ...string) {
	w.WriteString(strings.Repeat("  ", len(w.open)) + "<" + name)
	for i := 0; i+1 < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			w.WriteString(" " + pairs[i] + `="` + escape(pairs[i+1]) + `"`)
		}
	}
	w.WriteString(end + "\n")
}

func (w *writer) begin(name string, pairs ...string) {
	w.tag(name, ">", pairs...)
	w.open = append(w.open, name)
}

func (w *writer) leaf(name string, pairs ...string) { w.tag(name, "/>", pairs...) }

func (w *writer) text(name, text string, pairs ...string) {
	if text != "" {
		w.tag(name, ">"+escape(text)+"</"+name+">", pairs...)
	}
}

func (w *writer) end() {
	name := w.open[len(w.open)-1]
	w.open = w.open[:len(w.open)-1]
	w.WriteString(strings.Repeat("  ", len(w.open)) + "</" + name + ">\n")
}

func yes(b bool) string {
	if b {
		return "true"
	}
	return ""
}

func count(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// writeBPMN is the model as a BPMN 2.0 file, which readBPMN reads back the same.
func (m *Model) writeBPMN() []byte {
	if m.byID == nil { // a published one is read by several at once
		m.index()
	}
	w := &writer{}
	w.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	w.begin("bpmn:definitions", "xmlns:bpmn", nsBPMN, "xmlns:bpmndi", nsDI, "xmlns:dc", nsDC, "xmlns:di", nsDD, "xmlns:nexus", nsOwn,
		"id", "Definitions_"+m.Key, "targetNamespace", nsOwn, "exporter", "Nexus GovStack Workflow")
	refs := map[string]string{} // kind and name to id
	for _, n := range m.Nodes {
		e := n.Event
		if e == nil || e.Name == "" || !slices.Contains([]string{kindMessage, kindSignal, kindError, kindEscalation}, e.Kind) {
			continue
		}
		key := e.Kind + " " + e.Name
		if refs[key] != "" {
			continue
		}
		refs[key] = fmt.Sprintf("%s_%d", e.Kind, len(refs)+1)
		if e.Kind == kindError || e.Kind == kindEscalation {
			w.leaf("bpmn:"+e.Kind, "id", refs[key], "name", e.Name, e.Kind+"Code", e.Name)
		} else {
			w.leaf("bpmn:"+e.Kind, "id", refs[key], "name", e.Name)
		}
	}
	pools := false
	for _, n := range m.Nodes {
		pools = pools || n.Type == "participant"
	}
	if pools {
		w.begin("bpmn:collaboration", "id", "Collaboration_"+m.Key)
		first := true
		for _, n := range m.Nodes {
			if n.Type == "participant" {
				ref := ""
				if first { // the others are only drawn
					ref = m.Key
				}
				first = false
				w.leaf("bpmn:participant", "id", n.ID, "name", n.Name, "processRef", ref)
			}
		}
		for _, f := range m.Flows {
			if f.Kind == flowMessage {
				w.leaf("bpmn:messageFlow", "id", f.ID, "name", f.Name, "sourceRef", f.From, "targetRef", f.To)
			}
		}
		w.end()
	}
	executable := "false"
	if m.Executable {
		executable = "true"
	}
	w.begin("bpmn:process", "id", m.Key, "name", m.Name, "processType", m.Type, "isExecutable", executable, "isClosed", yes(m.Closed))
	w.text("bpmn:documentation", m.Description)
	m.writeLanes(w)
	m.writeInside(w, "", refs)
	w.end()

	plane := m.Key
	if pools {
		plane = "Collaboration_" + m.Key
	}
	w.begin("bpmndi:BPMNDiagram", "id", "Diagram_"+m.Key)
	w.begin("bpmndi:BPMNPlane", "id", "Plane_"+m.Key, "bpmnElement", plane)
	for _, n := range m.Nodes {
		if n.W == 0 || n.H == 0 {
			continue // it was never drawn
		}
		more := ""
		if n.Type == "subProcess" {
			more = "true"
		}
		w.begin("bpmndi:BPMNShape", "id", n.ID+"_shape", "bpmnElement", n.ID, "isExpanded", more)
		w.leaf("dc:Bounds", "x", strconv.Itoa(n.X), "y", strconv.Itoa(n.Y), "width", strconv.Itoa(n.W), "height", strconv.Itoa(n.H))
		w.end()
	}
	for _, f := range m.Flows {
		if len(f.Points) == 0 {
			continue
		}
		w.begin("bpmndi:BPMNEdge", "id", f.ID+"_edge", "bpmnElement", f.ID)
		for _, p := range f.Points {
			w.leaf("di:waypoint", "x", strconv.Itoa(p[0]), "y", strconv.Itoa(p[1]))
		}
		w.end()
	}
	w.end()
	w.end()
	w.end()
	return w.Bytes()
}

func (m *Model) writeLanes(w *writer) {
	began := false
	for _, l := range m.Nodes {
		if l.Type != "lane" {
			continue
		}
		if !began {
			w.begin("bpmn:laneSet", "id", "Lanes_"+m.Key)
			began = true
		}
		w.begin("bpmn:lane", "id", l.ID, "name", l.Name)
		for _, n := range m.Nodes {
			if n.Parent == "" && !n.drawn() && m.laneOf(n) == l.Name {
				w.text("bpmn:flowNodeRef", n.ID)
			}
		}
		w.end()
	}
	if began {
		w.end()
	}
}

func (m *Model) writeInside(w *writer, parent string, refs map[string]string) {
	in := map[string]bool{}
	for _, n := range m.Nodes {
		if n.Parent != parent || n.Type == "lane" || n.Type == "participant" {
			continue
		}
		in[n.ID] = true
		switch n.Type {
		case "textAnnotation":
			w.begin("bpmn:textAnnotation", "id", n.ID)
			w.text("bpmn:text", n.Name)
			w.end()
		case "group":
			w.leaf("bpmn:group", "id", n.ID)
		case "dataObjectReference":
			w.leaf("bpmn:dataObject", "id", n.ID+"_object")
			w.leaf("bpmn:dataObjectReference", "id", n.ID, "name", n.Name, "dataObjectRef", n.ID+"_object")
		case "dataStoreReference":
			w.leaf("bpmn:dataStoreReference", "id", n.ID, "name", n.Name)
		default:
			m.writeNode(w, n, refs)
		}
	}
	for _, f := range m.Flows {
		if !in[f.From] && (f.Kind != flowAssociation || !in[f.To]) {
			continue
		}
		switch f.Kind {
		case flowAssociation:
			w.leaf("bpmn:association", "id", f.ID, "sourceRef", f.From, "targetRef", f.To)
		case "":
			if f.Condition == "" {
				w.leaf("bpmn:sequenceFlow", "id", f.ID, "name", f.Name, "sourceRef", f.From, "targetRef", f.To)
				continue
			}
			w.begin("bpmn:sequenceFlow", "id", f.ID, "name", f.Name, "sourceRef", f.From, "targetRef", f.To)
			w.text("bpmn:conditionExpression", f.Condition)
			w.end()
		}
	}
}

func (m *Model) writeNode(w *writer, n *Node, refs map[string]string) {
	pairs := []string{"id", n.ID, "name", n.Name, "attachedToRef", n.AttachedTo, "default", n.Default, "calledElement", n.Calls}
	if n.KeepsRunning && n.Type == "startEvent" {
		pairs = append(pairs, "isInterrupting", "false")
	} else if n.KeepsRunning {
		pairs = append(pairs, "cancelActivity", "false")
	}
	pairs = append(pairs, "triggeredByEvent", yes(n.ByEvent), "isForCompensation", yes(n.Undoes))
	if n.Type == "scriptTask" {
		pairs = append(pairs, "scriptFormat", "javascript")
	}
	ref := ""
	if n.Event != nil {
		ref = refs[n.Event.Kind+" "+n.Event.Name]
	}
	if n.Type == "sendTask" || n.Type == "receiveTask" {
		pairs = append(pairs, "messageRef", ref)
	}
	name := n.Type
	if n.Transaction {
		name = "transaction"
	}
	w.begin("bpmn:"+name, pairs...)
	writeOurs(w, n)
	for _, f := range m.in[n.ID] {
		w.text("bpmn:incoming", f.ID)
	}
	for _, f := range m.out[n.ID] {
		w.text("bpmn:outgoing", f.ID)
	}
	if l := n.Loop; l != nil && l.repeats() {
		w.begin("bpmn:standardLoopCharacteristics", "testBefore", yes(l.First), "loopMaximum", count(l.Most))
		w.text("bpmn:loopCondition", l.While)
		w.end()
	} else if l != nil {
		w.begin("bpmn:multiInstanceLoopCharacteristics", "isSequential", yes(l.Sequential))
		w.text("bpmn:completionCondition", l.Until)
		w.end()
	}
	w.text("bpmn:script", n.Script)
	if n.Type == "subProcess" {
		m.writeInside(w, n.ID, refs)
	}
	if e := n.Event; e != nil && slices.Contains(events, n.Type) {
		name := "bpmn:" + e.Kind + "EventDefinition"
		switch e.Kind {
		case kindTimer:
			w.begin(name)
			w.text("bpmn:timeDate", e.At)
			w.text("bpmn:timeDuration", e.After)
			w.text("bpmn:timeCycle", e.Every)
			w.end()
		case kindTerminate, kindCancel:
			w.leaf(name)
		case kindCompensate:
			w.leaf(name, "activityRef", e.Name)
		case kindLink:
			w.leaf(name, "name", e.Name)
		case kindCondition:
			w.begin(name)
			w.text("bpmn:condition", e.When)
			w.end()
		default:
			w.leaf(name, e.Kind+"Ref", ref)
		}
	}
	w.end()
}

func writeOurs(w *writer, n *Node) {
	key := n.Event != nil && n.Event.Key != ""
	if len(n.Inputs)+len(n.Outputs)+len(n.Fields)+len(n.Rules) == 0 && n.Call == nil && n.Send == nil && n.Task == nil && n.Loop == nil && !key {
		return
	}
	w.begin("bpmn:extensionElements")
	if c := n.Call; c != nil {
		w.begin("nexus:call", "connection", c.Connection, "method", c.Method, "path", c.Path, "retries", count(c.Retries), "timeout", count(c.Timeout))
		for _, h := range c.Headers {
			w.leaf("nexus:header", "name", h.Name, "value", h.Value)
		}
		w.text("nexus:body", c.Body)
		w.end()
	}
	if s := n.Send; s != nil {
		w.leaf("nexus:send", "connection", s.Connection, "path", s.Path)
	}
	if key {
		w.text("nexus:key", n.Event.Key)
	}
	if t := n.Task; t != nil {
		w.leaf("nexus:task", "assignee", t.Assignee, "groups", strings.Join(t.Groups, ", "), "due", t.Due)
	}
	for _, f := range n.Fields {
		w.begin("nexus:field", "name", f.Name, "title", f.Title, "type", f.Type, "required", yes(f.Required))
		for _, o := range f.Options {
			w.text("nexus:option", o)
		}
		w.end()
	}
	for _, v := range n.Inputs {
		w.leaf("nexus:input", "name", v.Name, "value", v.Value)
	}
	for _, v := range n.Outputs {
		w.leaf("nexus:output", "name", v.Name, "value", v.Value)
	}
	for _, u := range n.Rules {
		w.begin("nexus:rule", "when", u.When)
		for _, v := range u.Set {
			w.leaf("nexus:set", "name", v.Name, "value", v.Value)
		}
		w.end()
	}
	if l := n.Loop; l != nil {
		w.leaf("nexus:loop", "over", l.Over, "item", l.Item, "collect", l.Collect, "into", l.Into)
	}
	w.end()
}
