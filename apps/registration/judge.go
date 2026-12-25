package main

import (
	"math"
	"net/mail"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Judging is working out what an application is with the values it has: which
// questions are asked, what the formulas give, who has to register for what,
// which documents and fees that takes, and what is still missing. It is done
// here only: the pages ask for it at every change.

// situation is what is known of an application.
type situation struct {
	service  *Service
	catalogs map[string][]Option
	lang     string
	today    time.Time

	values      map[string]any
	chosen      []string
	claims      map[string]any  // who signed in
	ownPortal   bool            // and it was here
	application map[string]any  // its number and dates
	documents   map[string]bool // that are there; false is that it has to be given again
	paid        map[string]float64
	been        map[string]bool // the roles that have had it
}

// State is the judgement.
type State struct {
	Values        map[string]any      `json:"values"`
	Shown         []string            `json:"shown"`
	Screens       []string            `json:"screens"`
	Registrations []RegistrationState `json:"registrations"`
	Documents     []DocumentState     `json:"documents"`
	Fees          []FeeState          `json:"fees"`
	Results       []ResultState       `json:"results"`
	Faults        []FieldFault        `json:"faults"`
	Ready         bool                `json:"ready"` // it can be sent

	shown map[string]bool
	sc    scope
}

// RegistrationState is one that the applicant is a subject of.
type RegistrationState struct {
	ID        string `json:"id"`
	Mandatory bool   `json:"mandatory"`
	Chosen    bool   `json:"chosen"`
}

// DocumentState is a document that is asked for, once for all registrations.
type DocumentState struct {
	Document      string   `json:"document"`
	How           []string `json:"how"`
	Optional      bool     `json:"optional"`
	Registrations []string `json:"registrations"`
	There         bool     `json:"there"`
}

// FeeState is a fee that applies. Amount is nil while it is not known.
type FeeState struct {
	ID           string   `json:"id"`
	Registration string   `json:"registration"`
	Amount       *float64 `json:"amount"`
	Currency     string   `json:"currency"`
	Before       string   `json:"before"`
	Paid         bool     `json:"paid"`
	Due          float64  `json:"due"` // what is left to pay

	late bool // the role that it is to be paid before has had the application
}

// ResultState is what the applicant will get.
type ResultState struct {
	Registration string `json:"registration"`
	Document     string `json:"document"`

	result *Result
}

// FieldFault is what is wrong with an answer.
type FieldFault struct {
	Screen  string `json:"screen"`
	Field   string `json:"field"` // "children.2.name" is in a table
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (w *Condition) holds(s *Service, sc scope) bool {
	if w == nil {
		return true
	}
	if sc.holds == nil {
		sc.holds = map[string]bool{}
	}
	for _, one := range w.All {
		if !one.holds(s, sc) {
			return false
		}
	}
	if len(w.Any) > 0 && !slices.ContainsFunc(w.Any, func(one *Condition) bool { return one.holds(s, sc) }) {
		return false
	}
	if w.Not != nil && w.Not.holds(s, sc) {
		return false
	}
	if w.Determinant != "" {
		// Several can use the same one, and each of these be used by several.
		holds, known := sc.holds[w.Determinant]
		if !known {
			d := s.determinant(w.Determinant)
			holds = d != nil && d.When.holds(s, sc)
			sc.holds[w.Determinant] = holds
		}
		if !holds {
			return false
		}
	}
	if w.Formula != "" && !truthy(formula(w.Formula, sc)) {
		return false
	}
	if w.Field == "" {
		return true
	}
	v := formula(w.Field, sc)
	switch w.Op {
	case "empty":
		return isEmpty(v)
	case "filled":
		return !isEmpty(v)
	case "contains":
		return truthy(functions["CONTAINS"].do(sc, []any{v, w.Value}))
	}
	return compareValues(w.Op, v, w.Value)
}

// judge works everything out. What is shown depends on values, and the other
// way round, so it goes on until nothing changes any more.
func (in *situation) judge() *State {
	var st *State
	values := map[string]any{}
	for range 20 {
		st = in.pass(values)
		if reflect.DeepEqual(st.Values, values) {
			break
		}
		values = st.Values
	}
	in.requirements(st)
	in.faults(st)
	st.Ready = len(st.Faults) == 0
	return st
}

func (in *situation) scope(values map[string]any, registrations []string) scope {
	all := make(map[string]any, len(values)+3)
	for k, v := range values {
		all[k] = v
	}
	list := make([]any, len(registrations))
	for i, id := range registrations {
		list[i] = id
	}
	all["registrations"], all["applicant"], all["application"] = list, in.claims, in.application
	return scope{values: all, today: in.today, holds: map[string]bool{}}
}

func (st *State) chosen() []string {
	out := []string{}
	for _, r := range st.Registrations {
		if r.Chosen {
			out = append(out, r.ID)
		}
	}
	return out
}

// pass works out the values from those of the pass before.
func (in *situation) pass(before map[string]any) *State {
	s := in.service
	st := &State{Values: map[string]any{}, Shown: []string{}, Screens: []string{}, Registrations: []RegistrationState{}, Documents: []DocumentState{},
		Fees: []FeeState{}, Results: []ResultState{}, Faults: []FieldFault{}, shown: map[string]bool{}}
	sc := in.scope(before, in.chosen)
	for _, r := range s.Registrations {
		must := r.Mandatory == "all" || r.Mandatory == "some" && r.MandatoryWhen.holds(s, sc)
		may := r.Optional == "all" || r.Optional == "some" && r.OptionalWhen.holds(s, sc)
		if must || may {
			st.Registrations = append(st.Registrations, RegistrationState{r.ID, must, must || slices.Contains(in.chosen, r.ID)})
		}
	}
	chosen := st.chosen()
	sc = in.scope(before, chosen)
	st.sc = sc
	for _, c := range s.Screens {
		if c.Off || !c.When.holds(s, sc) {
			continue
		}
		st.Screens = append(st.Screens, c.ID)
		in.show(st, c.Elements, chosen)
	}
	for _, r := range s.Roles {
		in.show(st, r.Elements, chosen)
	}
	return st
}

func (in *situation) show(st *State, all []*Element, chosen []string) {
	for _, e := range all {
		if !e.When.holds(in.service, st.sc) || len(e.Registrations) > 0 && !slices.ContainsFunc(e.Registrations, func(id string) bool { return slices.Contains(chosen, id) }) {
			continue
		}
		st.shown[e.ID] = true
		st.Shown = append(st.Shown, e.ID)
		if e.Type == typeBlock {
			in.show(st, e.Elements, chosen)
		}
		if e.isField() {
			if v := in.value(e, in.values, st.sc); v != nil {
				st.Values[e.ID] = v
			}
		}
	}
}

// value is what a field has: worked out, from the sign-in, as it was filled in,
// or its default. One that is not valid is nil here, and a fault later.
func (in *situation) value(e *Element, from map[string]any, sc scope) any {
	if e.Formula != "" {
		return in.fit(e, formula(e.Formula, sc))
	}
	if claim, there := in.claims[e.Claim]; e.Claim != "" && there {
		return in.fit(e, claim)
	}
	raw, there := from[e.ID]
	if !there && e.Default != "" {
		raw = formula(e.Default, sc)
	}
	if e.Type != typeTable {
		return in.fit(e, raw)
	}
	rows, _ := raw.([]any)
	out := []any{}
	for _, one := range rows {
		row, _ := one.(map[string]any)
		out = append(out, in.row(e, row, sc))
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// row is a row of a table, with its own formulas.
func (in *situation) row(e *Element, raw map[string]any, sc scope) map[string]any {
	row := map[string]any{}
	for range 5 {
		inner := within(sc, "row", row)
		next := map[string]any{}
		for _, col := range e.Elements {
			if col.isField() && col.When.holds(in.service, inner) {
				if v := in.value(col, raw, inner); v != nil {
					next[col.ID] = v
				}
			}
		}
		if reflect.DeepEqual(next, row) {
			break
		}
		row = next
	}
	return row
}

func within(sc scope, name string, v any) scope {
	all := make(map[string]any, len(sc.values)+1)
	for k, x := range sc.values {
		all[k] = x
	}
	all[name] = v
	return scope{values: all, today: sc.today, holds: map[string]bool{}}
}

func (in *situation) fit(e *Element, raw any) any {
	v, _ := in.accept(e, raw)
	return v
}

var (
	patterns sync.Map // pattern to *regexp.Regexp
	phone    = regexp.MustCompile(`^\+?[0-9][0-9 ()-]{4,24}$`)
)

// pattern is a regular expression that the whole of a text has to match.
func pattern(text string) (*regexp.Regexp, error) {
	if p, ok := patterns.Load(text); ok {
		return p.(*regexp.Regexp), nil
	}
	p, err := regexp.Compile(`^(?:` + text + `)$`)
	if err == nil {
		patterns.Store(text, p)
	}
	return p, err
}

// accept makes of what was sent a value of the element's type, or says why it
// is none.
func (in *situation) accept(e *Element, raw any) (any, string) {
	if text, is := raw.(string); is {
		raw = strings.TrimSpace(text)
	}
	if isEmpty(raw) {
		return nil, ""
	}
	switch e.Type {
	case typeNumber:
		n, ok := numeric(raw)
		if !ok {
			return nil, "NUMBER"
		}
		return n, ""
	case typeDate:
		t, ok := asDate(raw)
		if !ok {
			return nil, "DATE"
		}
		return t.Format(dateLayout), ""
	case typeCheck:
		if !truthy(raw) {
			return nil, ""
		}
		return true, ""
	case typeMany:
		out := []any{}
		list, _ := raw.([]any)
		if list == nil {
			list = []any{raw}
		}
		for _, v := range list {
			if !in.isChoice(e, asText(v)) {
				return nil, "CHOICE"
			}
			out = append(out, asText(v))
		}
		return out, ""
	case typeTable:
		if list, is := raw.([]any); is {
			return list, ""
		}
		return nil, "CHOICE"
	}
	if _, is := raw.(map[string]any); is {
		return nil, "PATTERN"
	}
	text := limited(asText(raw))
	switch e.Type {
	case "select", "radio":
		if !in.isChoice(e, text) {
			return nil, "CHOICE"
		}
	case "email":
		if a, err := mail.ParseAddress(text); err != nil || a.Address != text || !strings.Contains(text, ".") {
			return nil, "EMAIL"
		}
	case "phone":
		if !phone.MatchString(text) {
			return nil, "PHONE"
		}
	}
	return text, ""
}

func (in *situation) choices(e *Element) []Option {
	if e.Catalog != "" {
		return in.catalogs[e.Catalog]
	}
	return e.Options
}

func (in *situation) isChoice(e *Element, v string) bool {
	return slices.ContainsFunc(in.choices(e), func(o Option) bool { return o.Value == v })
}

func (r *Rules) broken(in *situation, v any, sc scope) (code, about string) {
	if r == nil {
		return "", ""
	}
	text := asText(v)
	length := utf8.RuneCountInString(text)
	if n, is := v.(float64); is {
		if r.Min != nil && n < *r.Min {
			return "MIN", asText(*r.Min)
		}
		if r.Max != nil && n > *r.Max {
			return "MAX", asText(*r.Max)
		}
	}
	if p, err := pattern(r.Pattern); r.Pattern != "" && (err != nil || !p.MatchString(text)) {
		return "PATTERN", ""
	}
	switch {
	case length < r.MinLength:
		return "MIN_LENGTH", strconv.Itoa(r.MinLength)
	case r.MaxLength > 0 && length > r.MaxLength:
		return "MAX_LENGTH", strconv.Itoa(r.MaxLength)
	case r.Contains != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(r.Contains)):
		return "CONTAINS", r.Contains
	case r.Mask != "" && !fitsMask(r.Mask, text):
		return "MASK", r.Mask
	}
	if at, is := asDate(v); is {
		if t, ok := asDate(formula(r.Earliest, sc)); ok && at.Before(t) {
			return "EARLIEST", t.Format(dateLayout)
		}
		if t, ok := asDate(formula(r.Latest, sc)); ok && at.After(t) {
			return "LATEST", t.Format(dateLayout)
		}
		age := years(at, in.today)
		if r.OlderThan != nil && age < *r.OlderThan {
			return "OLDER", strconv.Itoa(*r.OlderThan)
		}
		if r.YoungerThan != nil && age >= *r.YoungerThan {
			return "YOUNGER", strconv.Itoa(*r.YoungerThan)
		}
	}
	if r.Formula != "" && !truthy(formula(r.Formula, within(sc, "value", v))) {
		return "RULE", ""
	}
	return "", ""
}

func fitsMask(mask, text string) bool {
	m, t := []rune(mask), []rune(text)
	if len(m) != len(t) {
		return false
	}
	for i, c := range m {
		switch c {
		case '9':
			if !unicode.IsDigit(t[i]) {
				return false
			}
		case 'A':
			if !unicode.IsLetter(t[i]) {
				return false
			}
		case '*':
			if !unicode.IsLetter(t[i]) && !unicode.IsDigit(t[i]) {
				return false
			}
		default:
			if c != t[i] {
				return false
			}
		}
	}
	return true
}

// requirements are what the chosen registrations ask for and give, each
// document once.
func (in *situation) requirements(st *State) {
	s := in.service
	chosen := st.chosen()
	st.sc = in.scope(st.Values, chosen)
	made := map[string]bool{}
	for _, id := range chosen {
		for _, g := range s.registration(id).Results {
			if g.When.holds(s, st.sc) && !made[g.Document] {
				made[g.Document] = true
				st.Results = append(st.Results, ResultState{id, g.Document, g})
			}
		}
	}
	for _, id := range chosen {
		r := s.registration(id)
		for _, n := range r.Documents {
			// What one registration gives, another need not be brought.
			if made[n.Document] || !n.When.holds(s, st.sc) {
				continue
			}
			i := slices.IndexFunc(st.Documents, func(d DocumentState) bool { return d.Document == n.Document })
			if i < 0 {
				there, known := in.documents[n.Document]
				i = len(st.Documents)
				st.Documents = append(st.Documents, DocumentState{Document: n.Document, Optional: true, There: known && there})
			}
			d := &st.Documents[i]
			d.Optional = d.Optional && n.Optional
			d.Registrations = append(d.Registrations, id)
			if !slices.Contains(d.How, n.How) {
				d.How = append(d.How, n.How)
			}
		}
		for _, f := range r.Fees {
			if !f.When.holds(s, st.sc) {
				continue
			}
			fee := FeeState{ID: f.ID, Registration: id, Currency: f.Currency, Before: f.Before, late: in.been[f.Before]}
			amount, known := f.Amount, true
			if f.Formula != "" {
				amount, known = numeric(formula(f.Formula, st.sc))
			}
			if known {
				amount = math.Round(amount*100) / 100
				if amount <= 0 {
					continue
				}
				fee.Amount = &amount
				fee.Due = max(0, math.Round((amount-in.paid[f.ID])*100)/100)
				fee.Paid = fee.Due == 0
			}
			st.Fees = append(st.Fees, fee)
		}
	}
}

// faults are what keeps the applicant from sending.
func (in *situation) faults(st *State) {
	s := in.service
	add := func(screen, field, code, about string) {
		st.Faults = append(st.Faults, FieldFault{screen, field, code, say(in.lang, code, about)})
	}
	last := func(kind string) string {
		for _, c := range s.Screens {
			if c.Kind == kind && slices.Contains(st.Screens, c.ID) {
				return c.ID
			}
		}
		return ""
	}
	if len(st.Registrations) == 0 {
		add(last(screenGuide), "", "NO_SUBJECT", "")
	} else if len(st.chosen()) == 0 {
		add(last(screenGuide), "", "NOT_CHOSEN", "")
	}
	for _, c := range s.Screens {
		if slices.Contains(st.Screens, c.ID) {
			st.Faults = append(st.Faults, in.wrong(st, c.ID, c.Elements)...)
		}
	}
	for _, d := range st.Documents {
		name := s.document(d.Document).Name.in(in.lang)
		there, known := in.documents[d.Document]
		switch {
		case !slices.Contains(d.How, "upload"):
		case known && !there:
			add(last(screenDocuments), d.Document, "DOCUMENT_BAD", name)
		case !known && !d.Optional:
			add(last(screenDocuments), d.Document, "DOCUMENT", name)
		}
	}
	for _, f := range st.Fees {
		name := byID(s.registration(f.Registration).Fees, f.ID, func(f *Fee) string { return f.ID }).Name.in(in.lang)
		switch {
		case f.Before != "":
		case f.Amount == nil:
			add(last(screenPayment), f.ID, "FEE", name)
		case !f.Paid && !s.takesCash():
			add(last(screenPayment), f.ID, "UNPAID", name)
		}
	}
}

// wrong is what is wrong with the answers to some elements.
func (in *situation) wrong(st *State, screen string, all []*Element) []FieldFault {
	var out []FieldFault
	check := func(e *Element, at string, raw, v any, sc scope) {
		code, about := "", ""
		if e.Formula == "" {
			_, code = in.accept(e, raw)
		}
		switch {
		case code != "":
		case v == nil && e.Required && e.Claim != "" && in.ownPortal && isEmpty(in.claims[e.Claim]):
			code = "CLAIM"
		case v == nil && e.Required:
			code = "REQUIRED"
		case v != nil:
			code, about = e.Rules.broken(in, v, sc)
		}
		if code == "" {
			return
		}
		f := FieldFault{screen, at, code, say(in.lang, code, about)}
		if e.Rules != nil && code != "REQUIRED" && code != "CLAIM" {
			if own := e.Rules.Message.in(in.lang); own != "" {
				f.Message = own
			}
		}
		out = append(out, f)
	}
	each(all, func(e *Element) {
		if !st.shown[e.ID] || !e.isField() {
			return
		}
		raw := in.values[e.ID]
		if claim, there := in.claims[e.Claim]; e.Claim != "" && there {
			raw = claim
		}
		check(e, e.ID, raw, st.Values[e.ID], st.sc)
		if e.Type != typeTable {
			return
		}
		rows, _ := raw.([]any)
		now, _ := st.Values[e.ID].([]any)
		for i, one := range rows {
			if i >= len(now) {
				break
			}
			given, _ := one.(map[string]any)
			row, _ := now[i].(map[string]any)
			inner := within(st.sc, "row", row)
			for _, col := range e.Elements {
				if col.When.holds(in.service, inner) {
					check(col, e.ID+"."+strconv.Itoa(i)+"."+col.ID, given[col.ID], row[col.ID], inner)
				}
			}
		}
	})
	return out
}
