package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A service is what an analyst makes: registrations that people apply for
// together, what each asks and gives, the screens that people fill in, and the
// roles that an application goes through. It is one JSON document.

// Text is in several languages: {"mn": "Нэр", "en": "Name"}. Written as one
// text it is the same in all of them.
type Text map[string]string

// UnmarshalJSON reads both ways of writing it.
func (t *Text) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*t = nil
		if one != "" {
			*t = Text{"": one}
		}
		return nil
	}
	return json.Unmarshal(b, (*map[string]string)(t))
}

// MarshalJSON writes one text as one.
func (t Text) MarshalJSON() ([]byte, error) {
	if len(t) == 0 {
		return []byte(`""`), nil
	}
	if one, is := t[""]; is && len(t) == 1 {
		return json.Marshal(one)
	}
	return json.Marshal(map[string]string(t))
}

// in is the text in a language, or in whichever it has.
func (t Text) in(languages ...string) string {
	for _, l := range append(languages, "") {
		if s := t[l]; s != "" {
			return s
		}
	}
	for _, l := range []string{"mn", "en"} {
		if s := t[l]; s != "" {
			return s
		}
	}
	for _, s := range t {
		return s
	}
	return ""
}

// Condition is when something applies: one comparison, a determinant by its id,
// a formula, or several of these joined.
type Condition struct {
	All         []*Condition `json:"all,omitempty"`
	Any         []*Condition `json:"any,omitempty"`
	Not         *Condition   `json:"not,omitempty"`
	Determinant string       `json:"determinant,omitempty"`
	Formula     string       `json:"formula,omitempty"`
	Field       string       `json:"field,omitempty"`
	Op          string       `json:"op,omitempty"` // = != < <= > >= contains empty filled
	Value       any          `json:"value,omitempty"`
}

// Determinant is a condition with a name, to use in several places.
type Determinant struct {
	ID   string     `json:"id"`
	Name Text       `json:"name"`
	When *Condition `json:"when"`
}

// Service is the whole definition.
type Service struct {
	Key         string   `json:"key"`
	Name        Text     `json:"name"`
	Description Text     `json:"description,omitempty"`
	Type        string   `json:"type"`      // Public, or Private: found only by those who have its address
	Languages   []string `json:"languages"` // the first is the main one

	Registrations []*Registration `json:"registrations"`
	Determinants  []*Determinant  `json:"determinants,omitempty"`
	Documents     []*Document     `json:"documents,omitempty"`
	Templates     []*Template     `json:"templates,omitempty"`
	Actions       []*Action       `json:"actions,omitempty"`
	Screens       []*Screen       `json:"screens"`
	Roles         []*Role         `json:"roles"`
	Start         []string        `json:"start"` // the roles that get an application first
	Messages      Messages        `json:"messages"`
}

// Messages says who may begin to write to the other.
type Messages struct {
	Applicant bool `json:"applicant"`
	Operator  bool `json:"operator"`
}

// Registration is one thing that people are registered for.
type Registration struct {
	ID          string `json:"id"`
	Name        Text   `json:"name"`
	Entity      string `json:"entity,omitempty"` // the institution in charge
	Description Text   `json:"description,omitempty"`
	Basis       Text   `json:"basis,omitempty"` // the law that says so

	// Who its subjects are. Each is "all", "some" with a condition, or nobody.
	Mandatory     string     `json:"mandatory,omitempty"`
	MandatoryWhen *Condition `json:"mandatoryWhen,omitempty"`
	Optional      string     `json:"optional,omitempty"`
	OptionalWhen  *Condition `json:"optionalWhen,omitempty"`

	Documents []*Need   `json:"documents,omitempty"`
	Fees      []*Fee    `json:"fees,omitempty"`
	Results   []*Result `json:"results,omitempty"`
}

// Document is a kind of document, which several registrations may ask for or
// give.
type Document struct {
	ID          string   `json:"id"`
	Name        Text     `json:"name"`
	Description Text     `json:"description,omitempty"`
	Accept      []string `json:"accept,omitempty"` // media types; none is PDF and pictures
	MaxMB       int      `json:"maxMB,omitempty"`
}

// Need is a document that a registration asks for.
type Need struct {
	Document string     `json:"document"`
	How      string     `json:"how"` // upload, bring to the front desk, or sign before an operator
	Optional bool       `json:"optional,omitempty"`
	When     *Condition `json:"when,omitempty"`
}

// Fee is an amount or a formula.
type Fee struct {
	ID          string     `json:"id"`
	Name        Text       `json:"name"`
	Description Text       `json:"description,omitempty"`
	Currency    string     `json:"currency"`
	Amount      float64    `json:"amount,omitempty"`
	Formula     string     `json:"formula,omitempty"`
	When        *Condition `json:"when,omitempty"`
	// Before is when it has to be paid: before sending when empty, before a
	// role gets the application, or before the result is handed over ("end").
	// Where a role takes cash, a fee without it can also be paid there.
	Before string `json:"before,omitempty"`
}

// Result is what a registration gives: a document of the service, made from a
// template or put there by an operator.
type Result struct {
	Document string     `json:"document"`
	Template string     `json:"template,omitempty"`
	When     *Condition `json:"when,omitempty"`
	// Number is how it is numbered, like "MCH-{YEAR(TODAY())}-{number}".
	Number string `json:"number,omitempty"`
	Months int    `json:"months,omitempty"` // how long it is valid; 0 is for ever
	// Signed results wait for an operator to put the signed file there.
	Signed bool `json:"signed,omitempty"`
}

// The kinds of screen, in the order in which they come.
const (
	screenGuide     = "guide"
	screenForm      = "form"
	screenDocuments = "documents"
	screenPayment   = "payment"
	screenSend      = "send"
)

var screenOrder = []string{screenGuide, screenForm, screenDocuments, screenPayment, screenSend}

// Screen is one step of applying.
type Screen struct {
	ID       string     `json:"id"`
	Kind     string     `json:"kind"`
	Name     Text       `json:"name"`
	Off      bool       `json:"off,omitempty"`
	When     *Condition `json:"when,omitempty"`
	Elements []*Element `json:"elements,omitempty"`
}

// The types of element. A block and a table have elements of their own.
const (
	typeBlock  = "block"
	typeTable  = "table"
	typeInfo   = "info"
	typeImage  = "image"
	typeButton = "button"
	typeCheck  = "checkbox"
	typeMany   = "checkboxes"
	typeNumber = "number"
	typeDate   = "date"
)

var fieldTypes = []string{"text", "paragraph", typeNumber, typeDate, typeCheck, "select", "radio", typeMany, "email", "phone", typeTable}

// Element is what stands on a screen.
type Element struct {
	ID       string     `json:"id"`
	Type     string     `json:"type"`
	Label    Text       `json:"label,omitempty"`
	Hint     Text       `json:"hint,omitempty"`
	Text     Text       `json:"text,omitempty"` // of an info, with formulas in braces
	When     *Condition `json:"when,omitempty"`
	Half     bool       `json:"half,omitempty"` // two of them stand side by side
	Image    string     `json:"image,omitempty"`
	Elements []*Element `json:"elements,omitempty"`

	// Of fields.
	Registrations []string `json:"registrations,omitempty"` // that need it; none is all
	Required      bool     `json:"required,omitempty"`
	Formula       string   `json:"formula,omitempty"` // it is worked out, not filled in
	Default       string   `json:"default,omitempty"` // a formula
	Claim         string   `json:"claim,omitempty"`   // comes from the sign-in, and stays as it came
	Options       []Option `json:"options,omitempty"`
	Catalog       string   `json:"catalog,omitempty"`
	Rules         *Rules   `json:"rules,omitempty"`
	Action        string   `json:"action,omitempty"`   // of a button when pressed, of a field when it changes
	Scan          bool     `json:"scan,omitempty"`     // can be read from a QR code
	ReadOnly      bool     `json:"readOnly,omitempty"` // only actions fill it in
}

// Option is one of what can be chosen.
type Option struct {
	Value string `json:"value"`
	Label Text   `json:"label"`
}

// Rules are what a value has to be.
type Rules struct {
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	MinLength   int      `json:"minLength,omitempty"`
	MaxLength   int      `json:"maxLength,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	Contains    string   `json:"contains,omitempty"`
	Mask        string   `json:"mask,omitempty"`     // 9 a digit, A a letter, * either
	Earliest    string   `json:"earliest,omitempty"` // formulas that give a date
	Latest      string   `json:"latest,omitempty"`
	OlderThan   *int     `json:"olderThan,omitempty"` // at least so many years ago
	YoungerThan *int     `json:"youngerThan,omitempty"`
	Formula     string   `json:"formula,omitempty"` // has to be true
	Message     Text     `json:"message,omitempty"` // said in place of the usual words
}

// Action is what happens when a button is pressed or a field changes.
type Action struct {
	ID    string     `json:"id"`
	Name  Text       `json:"name"`
	When  *Condition `json:"when,omitempty"`
	Steps []*Step    `json:"steps"`
}

// The steps of an action.
const (
	doCall     = "call"
	doSet      = "set"
	doValidate = "validate"
	doGo       = "go"
	doSay      = "say"
	doSend     = "send"
	doPDF      = "pdf"
)

// Step is one of what an action does. The next one is done when it succeeded.
type Step struct {
	Do string `json:"do"`
	// call: a request to a connection. Path and Query have formulas in braces.
	Connection string `json:"connection,omitempty"`
	Method     string `json:"method,omitempty"`
	Path       string `json:"path,omitempty"`
	Query      []Pair `json:"query,omitempty"`
	Send       []Pair `json:"send,omitempty"` // a name in the body, "a.b" inside another, and its formula
	OK         string `json:"ok,omitempty"`   // a formula over answer: whether it is good
	Fail       Text   `json:"fail,omitempty"` // what is said when it is not
	// call, set: the fields that are filled in, and their formulas.
	Save []Pair `json:"save,omitempty"`
	// go: a screen's id, or an https address.
	To string `json:"to,omitempty"`
	// say: on the screen. send: a message to the applicant.
	Text Text `json:"text,omitempty"`
	// pdf: made from a template, and handed over.
	Template string `json:"template,omitempty"`
}

// reads is whether what an action does goes by one of these values.
func (a *Action) reads(s *Service, names map[string]bool) bool {
	from := a.When.formulas(s, map[string]bool{})
	for _, t := range a.Steps {
		from = append(append(from, t.OK), holes(t.Path)...)
		for _, p := range slices.Concat(t.Query, t.Send, t.Save) {
			from = append(from, p.Value)
		}
	}
	return readAny(names, from...)
}

// formulas are all that a condition has, also in its determinants.
func (w *Condition) formulas(s *Service, seen map[string]bool) []string {
	if w == nil {
		return nil
	}
	out := append(w.Not.formulas(s, seen), w.Formula, w.Field)
	for _, one := range slices.Concat(w.All, w.Any) {
		out = append(out, one.formulas(s, seen)...)
	}
	if d := s.determinant(w.Determinant); d != nil && !seen[d.ID] {
		seen[d.ID] = true
		out = append(out, d.When.formulas(s, seen)...)
	}
	return out
}

// Pair is a name and a formula.
type Pair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// The decisions of a role, and where the application goes after each.
const (
	approved = "approved"
	rejected = "rejected"
	sentBack = "sentBack"
	theEnd   = "end"
)

// Role is one step of processing: people of some groups, or the block itself.
type Role struct {
	ID            string     `json:"id"`
	Name          Text       `json:"name"`
	Kind          string     `json:"kind"`                    // human or bot
	Registrations []string   `json:"registrations,omitempty"` // it works for; none is all
	Entity        string     `json:"entity,omitempty"`
	Groups        []string   `json:"groups,omitempty"` // whose people do it
	When          *Condition `json:"when,omitempty"`   // goes past it when not
	Days          int        `json:"days,omitempty"`   // how long it should take
	WaitForOthers bool       `json:"waitForOthers,omitempty"`
	// Approved, Rejected and SentBack are nil when the role cannot decide so.
	Approved *Outcome `json:"approved,omitempty"`
	Rejected *Outcome `json:"rejected,omitempty"`
	SentBack *Outcome `json:"sentBack,omitempty"`

	// Of people.
	Elements  []*Element `json:"elements,omitempty"`
	Documents []*Need    `json:"documents,omitempty"` // they add
	Gives     []string   `json:"gives,omitempty"`     // the results that are handed over when they approve
	Edits     bool       `json:"edits,omitempty"`     // may correct what the applicant wrote
	Cash      bool       `json:"cash,omitempty"`      // takes money at the desk
	Claim     bool       `json:"claim,omitempty"`     // has to take the task before deciding

	// Of a bot: what it does. It approves when every step succeeds.
	Action string `json:"action,omitempty"`
}

// Outcome is where an application goes: to roles, to the end, or back to its
// applicant, which is where one that is sent back goes when it says nothing.
type Outcome struct {
	To []string `json:"to,omitempty"`
}

// Template is a page with places for values.
type Template struct {
	ID        string  `json:"id"`
	Name      Text    `json:"name"`
	Size      string  `json:"size,omitempty"` // A4, A5 or card
	Landscape bool    `json:"landscape,omitempty"`
	Items     []*Item `json:"items"`
}

// Item is one thing on a template, at a place in millimetres.
type Item struct {
	ID    string     `json:"id"`
	Type  string     `json:"type"` // text, image, qr, line, box, group
	Name  string     `json:"name,omitempty"`
	X     float64    `json:"x"`
	Y     float64    `json:"y"`
	W     float64    `json:"w,omitempty"`
	H     float64    `json:"h,omitempty"`
	When  *Condition `json:"when,omitempty"`
	Text  Text       `json:"text,omitempty"` // with formulas in braces; of a QR code what it says
	Size  float64    `json:"size,omitempty"` // of letters, in points
	Bold  bool       `json:"bold,omitempty"`
	Align string     `json:"align,omitempty"` // left, center, right
	Color string     `json:"color,omitempty"` // #rrggbb
	Image string     `json:"image,omitempty"`
	Items []*Item    `json:"items,omitempty"` // of a group, from its corner
}

var (
	serviceKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)
	identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)
	language   = regexp.MustCompile(`^[a-z]{2,3}$`)
	currency   = regexp.MustCompile(`^[A-Z]{3}$`)
	color      = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	comparison = []string{"=", "!=", "<", "<=", ">", ">=", "contains", "empty", "filled"}
	// What formulas can read besides the fields.
	given = []string{"application", "applicant", "registrations", "answer", "certificate", "number", "decision"}
)

// Fault is what is wrong with a definition, and at which part of it.
type Fault struct {
	Where   string `json:"where"`
	Message string `json:"message"`
}

func (s *Service) languages() []string {
	if len(s.Languages) == 0 {
		return []string{"mn"}
	}
	return s.Languages
}

// title is a text in the service's main language.
func (s *Service) title(t Text) string { return t.in(s.languages()...) }

func (s *Service) registration(id string) *Registration {
	return byID(s.Registrations, id, func(r *Registration) string { return r.ID })
}
func (s *Service) document(id string) *Document {
	return byID(s.Documents, id, func(d *Document) string { return d.ID })
}
func (s *Service) action(id string) *Action {
	return byID(s.Actions, id, func(a *Action) string { return a.ID })
}
func (s *Service) role(id string) *Role {
	return byID(s.Roles, id, func(r *Role) string { return r.ID })
}
func (s *Service) template(id string) *Template {
	return byID(s.Templates, id, func(t *Template) string { return t.ID })
}
func (s *Service) determinant(id string) *Determinant {
	return byID(s.Determinants, id, func(d *Determinant) string { return d.ID })
}

func byID[T any](all []*T, id string, of func(*T) string) *T {
	for _, one := range all {
		if of(one) == id {
			return one
		}
	}
	return nil
}

func (e *Element) isField() bool { return slices.Contains(fieldTypes, e.Type) }

// each visits elements and those inside blocks, but not a table's columns.
func each(all []*Element, visit func(*Element)) {
	for _, e := range all {
		visit(e)
		if e.Type == typeBlock {
			each(e.Elements, visit)
		}
	}
}

// fields are every field there is, of screens and of roles.
func (s *Service) fields() map[string]*Element {
	out := map[string]*Element{}
	add := func(e *Element) {
		if e.isField() {
			out[e.ID] = e
		}
	}
	for _, c := range s.Screens {
		each(c.Elements, add)
	}
	for _, r := range s.Roles {
		each(r.Elements, add)
	}
	return out
}

// asksFor is whether a registration asks applicants for a document. The others
// are what roles add, and what is given.
func (s *Service) asksFor(document string) bool {
	return slices.ContainsFunc(s.Registrations, func(r *Registration) bool {
		return slices.ContainsFunc(r.Documents, func(n *Need) bool { return n.Document == document })
	})
}

// takesCash is whether fees can be paid at a desk. Then those that are due
// before sending can wait until that desk.
func (s *Service) takesCash() bool {
	return slices.ContainsFunc(s.Roles, func(r *Role) bool { return r.Cash })
}

// tidyUp makes one form of what can be written in several.
func (s *Service) tidyUp() {
	if s.Type == "" {
		s.Type = "Public"
	}
	if len(s.Languages) == 0 {
		s.Languages = []string{"mn"}
	}
	slices.SortStableFunc(s.Screens, func(a, b *Screen) int { return slices.Index(screenOrder, a.Kind) - slices.Index(screenOrder, b.Kind) })
	for _, r := range s.Roles {
		if r.Kind == "" {
			r.Kind = "human"
		}
	}
}

// checker collects the faults of a service.
type checker struct {
	s      *Service
	known  map[string]bool // what formulas may read
	ids    map[string]bool
	faults []Fault
}

func (c *checker) bad(where, message string, args ...any) {
	if len(c.faults) < 200 {
		c.faults = append(c.faults, Fault{where, fmt.Sprintf(message, args...)})
	}
}

// id notes an id, which nothing else of the same kind may have.
func (c *checker) id(kind, id string) {
	switch {
	case !identifier.MatchString(id):
		c.bad(id, "an id is Latin letters, digits and underscores, and does not begin with a digit: %q", id)
	case c.ids[kind+" "+id]:
		c.bad(id, "there are two with the id %s", id)
	}
	c.ids[kind+" "+id] = true
}

func (c *checker) named(where string, t Text) {
	if c.s.title(t) == "" {
		c.bad(where, "it has no name")
	}
}

func (c *checker) formula(where, text string, more ...string) {
	if text == "" {
		return
	}
	e, err := parse(text)
	if err != nil {
		c.bad(where, "%s", err.Error())
		return
	}
	names := map[string]bool{}
	e.names(names)
	for name := range names {
		if !c.known[name] && !slices.Contains(given, name) && !slices.Contains(more, name) {
			c.bad(where, "a formula reads %s, which is not a field", name)
		}
	}
}

func (c *checker) text(where string, t Text, more ...string) {
	for _, one := range t {
		for _, f := range holes(one) {
			c.formula(where, f, more...)
		}
	}
}

func (c *checker) when(where string, w *Condition, more ...string) {
	c.condition(where, w, 0, more)
}

func (c *checker) condition(where string, w *Condition, depth int, more []string) {
	if w == nil {
		return
	}
	if depth > 20 {
		c.bad(where, "its condition has too many groups inside each other")
		return
	}
	for _, one := range slices.Concat(w.All, w.Any) {
		if one == nil {
			c.bad(where, "a part of its condition is empty")
		}
		c.condition(where, one, depth+1, more)
	}
	c.condition(where, w.Not, depth+1, more)
	if w.Determinant != "" && c.s.determinant(w.Determinant) == nil {
		c.bad(where, "there is no determinant %s", w.Determinant)
	}
	c.formula(where, w.Formula, more...)
	if w.Field != "" {
		if !slices.Contains(comparison, w.Op) {
			c.bad(where, "%q is not a comparison", w.Op)
		}
		c.formula(where, w.Field, more...)
	}
}

func (c *checker) elements(all []*Element, depth int, columns bool) {
	if depth > 10 {
		c.bad(all[0].ID, "there are too many blocks inside each other")
		return
	}
	for _, e := range all {
		if e == nil {
			c.bad("", "an element is empty")
			continue
		}
		c.element(e, depth, columns)
	}
}

func (c *checker) element(e *Element, depth int, column bool) {
	s := c.s
	more := []string{}
	if column {
		more = append(more, "row")
	} else {
		c.id("element", e.ID)
		if slices.Contains(given, e.ID) || functions[strings.ToUpper(e.ID)].most != 0 || slices.Contains([]string{"and", "or", "not", "true", "false", "null", "row", "value", "today"}, strings.ToLower(e.ID)) {
			c.bad(e.ID, "%s has a meaning of its own in formulas: choose another id", e.ID)
		}
	}
	c.when(e.ID, e.When, more...)
	switch {
	case e.Type == typeBlock && !column:
		if len(e.Elements) > 0 {
			c.elements(e.Elements, depth+1, false)
		}
		return
	case e.Type == typeInfo && !column:
		c.text(e.ID, e.Text)
		if s.title(e.Text) == "" {
			c.bad(e.ID, "it says nothing")
		}
		return
	case e.Type == typeImage && !column:
		if e.Image == "" {
			c.bad(e.ID, "it has no picture")
		}
		return
	case !e.isField() && e.Type != typeButton || column && (e.Type == typeTable || e.Type == typeButton):
		c.bad(e.ID, "%q is not a type of element that can stand here", e.Type)
		return
	}
	if s.title(e.Label) == "" {
		c.bad(e.ID, "it has no name")
	}
	if e.Action != "" && s.action(e.Action) == nil {
		c.bad(e.ID, "there is no action %s", e.Action)
	}
	if e.Type == typeButton {
		if e.Action == "" {
			c.bad(e.ID, "the button does nothing")
		}
		return
	}
	for _, id := range e.Registrations {
		if s.registration(id) == nil {
			c.bad(e.ID, "there is no registration %s", id)
		}
	}
	c.formula(e.ID, e.Formula, more...)
	c.formula(e.ID, e.Default, more...)
	if slices.Contains([]string{"select", "radio", typeMany}, e.Type) {
		if len(e.Options) == 0 && e.Catalog == "" {
			c.bad(e.ID, "there is nothing to choose from")
		}
		values := map[string]bool{}
		for _, o := range e.Options {
			if o.Value == "" || values[o.Value] {
				c.bad(e.ID, "each choice has a value of its own")
			}
			values[o.Value] = true
		}
	}
	if e.Type == typeTable {
		if len(e.Elements) == 0 {
			c.bad(e.ID, "the table has no columns")
			return
		}
		seen := map[string]bool{}
		for _, col := range e.Elements {
			if col == nil || !identifier.MatchString(col.ID) || seen[col.ID] {
				c.bad(e.ID, "each column has an id of its own")
				continue
			}
			seen[col.ID] = true
		}
		c.elements(slices.DeleteFunc(slices.Clone(e.Elements), func(col *Element) bool { return col == nil }), depth+1, true)
	}
	if r := e.Rules; r != nil {
		if _, err := pattern(r.Pattern); err != nil {
			c.bad(e.ID, "its pattern is not a regular expression")
		}
		for _, f := range []string{r.Earliest, r.Latest, r.Formula} {
			c.formula(e.ID, f, append(more, "value")...)
		}
	}
}

func (c *checker) action(a *Action) {
	if a.When != nil {
		c.when(a.ID, a.When)
	}
	if len(a.Steps) == 0 {
		c.bad(a.ID, "it has no steps")
	}
	for _, t := range a.Steps {
		if t == nil {
			c.bad(a.ID, "a step is empty")
			continue
		}
		for _, p := range t.Save {
			if !c.known[p.Name] {
				c.bad(a.ID, "it fills in %s, which is not a field", p.Name)
			}
			c.formula(a.ID, p.Value)
		}
		c.text(a.ID, t.Text)
		c.text(a.ID, t.Fail)
		switch t.Do {
		case doCall:
			if t.Connection == "" {
				c.bad(a.ID, "a call says no connection")
			}
			if !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, t.Method) {
				c.bad(a.ID, "%q is not a method", t.Method)
			}
			if !strings.HasPrefix(t.Path, "/") || strings.ContainsAny(t.Path, "?#") {
				c.bad(a.ID, "the path begins with /, and has no ? or #")
			}
			for _, f := range holes(t.Path) {
				c.formula(a.ID, f)
			}
			for _, p := range slices.Concat(t.Query, t.Send) {
				if p.Name == "" {
					c.bad(a.ID, "something that is sent has no name")
				}
				c.formula(a.ID, p.Value)
			}
			c.formula(a.ID, t.OK)
		case doSet, doValidate:
		case doGo:
			if !strings.HasPrefix(t.To, "https://") && byID(c.s.Screens, t.To, func(s *Screen) string { return s.ID }) == nil {
				c.bad(a.ID, "it goes to %q, which is neither a screen nor an https address", t.To)
			}
		case doSay, doSend:
			if c.s.title(t.Text) == "" {
				c.bad(a.ID, "a message is empty")
			}
		case doPDF:
			if c.s.template(t.Template) == nil {
				c.bad(a.ID, "there is no template %q", t.Template)
			}
		default:
			c.bad(a.ID, "%q is not a step", t.Do)
		}
	}
}

func (c *checker) items(where string, all []*Item, depth int) {
	for _, i := range all {
		switch {
		case i == nil || depth > 10:
			c.bad(where, "a template has an empty part, or too many groups inside each other")
			return
		case !slices.Contains([]string{"text", "image", "qr", "line", "box", "group"}, i.Type):
			c.bad(where, "%q is not something for a template", i.Type)
		case i.Color != "" && !color.MatchString(i.Color):
			c.bad(where, "a colour is like #1a2b3c")
		case i.X < 0 || i.Y < 0 || i.W < 0 || i.H < 0 || i.X+i.Y+i.W+i.H > 2000 || i.Size < 0 || i.Size > 200:
			c.bad(where, "a part of it is outside the page")
		case i.Type == "image" && i.Image == "":
			c.bad(where, "it has an image without a picture")
		}
		c.when(where, i.When)
		c.text(where, i.Text)
		c.items(where, i.Items, depth+1)
	}
}

func (c *checker) needs(where string, all []*Need) {
	for _, n := range all {
		if n == nil || c.s.document(n.Document) == nil {
			c.bad(where, "it asks for a document that the service does not have")
			continue
		}
		if !slices.Contains([]string{"upload", "bring", "sign"}, n.How) {
			c.bad(where, "a document is to upload, to bring or to sign")
		}
		c.when(where, n.When)
	}
}

func (c *checker) registration(r *Registration) {
	s := c.s
	for what, when := range map[string]*Condition{r.Mandatory: r.MandatoryWhen, " " + r.Optional: r.OptionalWhen} {
		what = strings.TrimSpace(what)
		if what != "" && what != "all" && what != "some" {
			c.bad(r.ID, "a registration is for all or for some")
		}
		if what == "some" && when == nil {
			c.bad(r.ID, "it is for some, and does not say for whom")
		}
	}
	if r.Mandatory == "" && r.Optional == "" {
		c.bad(r.ID, "nobody is its subject: say for whom it is mandatory or optional")
	}
	c.when(r.ID, r.MandatoryWhen)
	c.when(r.ID, r.OptionalWhen)
	c.needs(r.ID, r.Documents)
	for _, f := range r.Fees {
		c.id("fee", f.ID)
		c.named(f.ID, f.Name)
		c.when(f.ID, f.When)
		c.formula(f.ID, f.Formula)
		if !currency.MatchString(f.Currency) {
			c.bad(f.ID, "a currency has three capital letters, like MNT")
		}
		if f.Formula == "" && f.Amount <= 0 {
			c.bad(f.ID, "it has no amount")
		}
		if f.Before != "" && f.Before != theEnd && s.role(f.Before) == nil {
			c.bad(f.ID, "it is to be paid before the role %s, which there is not", f.Before)
		}
	}
	for _, g := range r.Results {
		if s.document(g.Document) == nil {
			c.bad(r.ID, "it gives a document that the service does not have")
		}
		if g.Template != "" && s.template(g.Template) == nil {
			c.bad(r.ID, "there is no template %s", g.Template)
		}
		c.when(r.ID, g.When)
		for _, f := range holes(g.Number) {
			c.formula(r.ID, f)
		}
		if (g.Template == "" || g.Signed) && !slices.ContainsFunc(s.Roles, func(o *Role) bool { return slices.Contains(o.Gives, g.Document) }) {
			c.bad(r.ID, "no role gives %s, and it cannot be made without one", g.Document)
		}
		if g.Months < 0 || g.Months > 1200 {
			c.bad(r.ID, "a result is valid for up to 1200 months")
		}
	}
}

func (c *checker) role(r *Role) {
	s := c.s
	c.when(r.ID, r.When)
	for _, id := range r.Registrations {
		if s.registration(id) == nil {
			c.bad(r.ID, "there is no registration %s", id)
		}
	}
	switch r.Kind {
	case "human":
		if len(r.Groups) == 0 {
			c.bad(r.ID, "no group of people does it")
		}
		c.needs(r.ID, r.Documents)
		if len(r.Elements) > 0 {
			c.elements(r.Elements, 0, false)
		}
	case "bot":
		if s.action(r.Action) == nil {
			c.bad(r.ID, "the bot has nothing to do")
		} else if slices.ContainsFunc(s.action(r.Action).Steps, func(t *Step) bool { return t != nil && (t.Do == doGo || t.Do == doSay) }) {
			c.bad(r.ID, "a bot has no screen: its action cannot go somewhere or say something on one")
		}
	default:
		c.bad(r.ID, "a role is of people or of a bot")
	}
	if r.Approved == nil && r.Rejected == nil && r.SentBack == nil || r.Kind == "bot" && r.Approved == nil {
		c.bad(r.ID, "it can decide nothing")
	}
	for name, o := range map[string]*Outcome{approved: r.Approved, rejected: r.Rejected, sentBack: r.SentBack} {
		if o == nil {
			continue
		}
		if len(o.To) == 0 && name != sentBack {
			c.bad(r.ID, "it does not say where an application goes when it is %s", name)
		}
		for _, to := range o.To {
			if to != theEnd && s.role(to) == nil || to == theEnd && (len(o.To) > 1 || name == sentBack) {
				c.bad(r.ID, "it goes to %s, which is not a role", to)
			}
		}
	}
	for _, id := range r.Gives {
		if !slices.ContainsFunc(s.Registrations, func(g *Registration) bool {
			return slices.ContainsFunc(g.Results, func(x *Result) bool { return x.Document == id })
		}) {
			c.bad(r.ID, "it gives %s, which no registration results in", id)
		}
	}
	if len(r.Gives) > 0 && r.Approved == nil {
		c.bad(r.ID, "it gives a result, and cannot approve")
	}
}

// check is what keeps the service from being published.
func (s *Service) check() []Fault {
	c := &checker{s: s, known: map[string]bool{}, ids: map[string]bool{}, faults: []Fault{}}
	if err := s.whole(); err != nil {
		c.bad("", "%s", err.Error())
		return c.faults
	}
	for id := range s.fields() {
		c.known[id] = true
	}
	if !serviceKey.MatchString(s.Key) {
		c.bad("", "the key is small Latin letters, digits and hyphens")
	}
	c.named("", s.Name)
	if s.Type != "Public" && s.Type != "Private" {
		c.bad("", "the type is Public or Private")
	}
	for _, l := range s.Languages {
		if !language.MatchString(l) {
			c.bad("", "a language is like mn or en")
		}
	}
	for _, d := range s.Determinants {
		c.id("determinant", d.ID)
		c.named(d.ID, d.Name)
		if d.When == nil {
			c.bad(d.ID, "it has no condition")
		}
		c.when(d.ID, d.When)
	}
	if s.rounds() {
		c.bad("", "determinants use each other in a circle")
		return c.faults
	}
	for _, d := range s.Documents {
		c.id("document", d.ID)
		c.named(d.ID, d.Name)
		if d.MaxMB < 0 || d.MaxMB > maxFileMB {
			c.bad(d.ID, "a file is at most %d MB", maxFileMB)
		}
	}
	for _, t := range s.Templates {
		c.id("template", t.ID)
		c.named(t.ID, t.Name)
		c.items(t.ID, t.Items, 0)
		if !slices.Contains([]string{"", "A4", "A5", "card"}, t.Size) {
			c.bad(t.ID, "a page is A4, A5 or card")
		}
	}
	for _, a := range s.Actions {
		c.id("action", a.ID)
		c.named(a.ID, a.Name)
		c.action(a)
	}
	if len(s.Registrations) == 0 {
		c.bad("", "the service has no registration")
	}
	for _, r := range s.Registrations {
		c.id("registration", r.ID)
		c.named(r.ID, r.Name)
		c.registration(r)
	}
	kinds := map[string]int{}
	for _, e := range s.Screens {
		c.id("screen", e.ID)
		c.named(e.ID, e.Name)
		c.when(e.ID, e.When)
		if !slices.Contains(screenOrder, e.Kind) {
			c.bad(e.ID, "%q is not a kind of screen", e.Kind)
		}
		if kinds[e.Kind]++; kinds[e.Kind] > 1 && e.Kind != screenForm {
			c.bad(e.ID, "there are two screens of the kind %s", e.Kind)
		}
		if len(e.Elements) > 0 {
			c.elements(e.Elements, 0, false)
		}
	}
	if len(s.Roles) == 0 {
		c.bad("", "nobody processes the applications")
	}
	for _, r := range s.Roles {
		c.id("role", r.ID)
		c.named(r.ID, r.Name)
		c.role(r)
	}
	if len(s.Start) == 0 && len(s.Roles) > 0 {
		c.bad("", "it does not say which role gets the applications first")
	}
	for _, id := range s.Start {
		if s.role(id) == nil {
			c.bad("", "it starts with %s, which is not a role", id)
		}
	}
	return c.faults
}

// whole is whether every list has something at each of its places, so that the
// rest of the block need not ask.
func (s *Service) whole() error {
	empty := errors.New("a part of the service is null")
	if hasNil(s.Registrations) || hasNil(s.Determinants) || hasNil(s.Documents) || hasNil(s.Templates) || hasNil(s.Actions) || hasNil(s.Screens) || hasNil(s.Roles) {
		return empty
	}
	for _, r := range s.Registrations {
		if hasNil(r.Fees) || hasNil(r.Results) || hasNil(r.Documents) {
			return empty
		}
	}
	for _, c := range s.Screens {
		if !wholeElements(c.Elements) {
			return empty
		}
	}
	for _, r := range s.Roles {
		if !wholeElements(r.Elements) || hasNil(r.Documents) {
			return empty
		}
	}
	return nil
}

func wholeElements(all []*Element) bool {
	return !hasNil(all) && !slices.ContainsFunc(all, func(e *Element) bool { return !wholeElements(e.Elements) })
}

func hasNil[T any](all []*T) bool { return slices.Contains(all, nil) }

// rounds is whether a determinant comes to itself again.
func (s *Service) rounds() bool {
	var visit func(id string, above []string) bool
	var uses func(w *Condition) []string
	uses = func(w *Condition) []string {
		if w == nil {
			return nil
		}
		out := uses(w.Not)
		if w.Determinant != "" {
			out = append(out, w.Determinant)
		}
		for _, one := range slices.Concat(w.All, w.Any) {
			out = append(out, uses(one)...)
		}
		return out
	}
	done := map[string]bool{}
	visit = func(id string, above []string) bool {
		if slices.Contains(above, id) {
			return true
		}
		d := s.determinant(id)
		if d == nil || done[id] {
			return false
		}
		for _, next := range uses(d.When) {
			if visit(next, append(above, id)) {
				return true
			}
		}
		done[id] = true
		return false
	}
	return slices.ContainsFunc(s.Determinants, func(d *Determinant) bool { return visit(d.ID, nil) })
}
