package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// doc is a record as it is kept: values by the IDs of their fields.
type doc = map[string]any

// errValue is a value that is not what its field takes.
type errValue struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func (e errValue) Error() string { return e.Field + ": " + e.Message }

func wrong(field, format string, args ...any) error {
	return errValue{field, fmt.Sprintf(format, args...)}
}

const (
	keyRecord = "$recordId"   // a record's own number, beside its fields
	keyFile   = "$documentId" // GovStack's name for a file that is here
	keySealed = "$sealed"     // a secret, as it is kept
)

// parse turns what a caller wrote, by names, into what is kept, by IDs. It
// takes only fields of the caller's view, each with a value of its type; null
// takes a value away. Limits are checked later, on the whole record.
func parse(view *Field, content map[string]any, where string) (doc, error) {
	out := doc{}
	for name, v := range content {
		here := strings.TrimPrefix(where+"/"+name, "/")
		f := view.Properties[name]
		switch {
		case name == keyRecord && where == "":
			continue
		case f == nil:
			return nil, wrong(here, "there is no such field, or it is not yours to use")
		case f.masked, f.partial:
			return nil, wrong(here, "you are shown only a part of it, so it is not yours to write")
		}
		value, err := f.parse(v, here)
		if err != nil {
			return nil, err
		}
		out[strconv.Itoa(f.ID)] = value
	}
	return out, nil
}

func (f *Field) parse(v any, where string) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch f.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, wrong(where, "is an object")
		}
		switch f.Format {
		case formatPoint:
			lat, okLat := float(m["lat"])
			lon, okLon := float(m["lon"])
			if len(m) != 2 || !okLat || !okLon || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
				return nil, wrong(where, "is a point: lat and lon in degrees")
			}
			return m, nil
		case formatJSON:
			if isSealed(m) {
				return nil, wrong(where, "has nothing but %s, which is how a secret is kept", keySealed)
			}
			return m, nil
		}
		return parse(f, m, where)
	case "array":
		l, ok := v.([]any)
		if !ok {
			return nil, wrong(where, "is an array")
		}
		out := make([]any, 0, len(l))
		for i, one := range l {
			value, err := f.Items.parse(one, fmt.Sprintf("%s/%d", where, i))
			if err != nil {
				return nil, err
			}
			if value == nil {
				return nil, wrong(where, "has a line without a value")
			}
			if m, group := value.(doc); group && f.Items.isGroup() {
				maps.DeleteFunc(m, func(_ string, v any) bool { return v == nil })
			}
			out = append(out, value)
		}
		return out, nil
	case "boolean":
		if b, ok := v.(bool); ok {
			return b, nil
		}
		return nil, wrong(where, "is true or false")
	case "number", "integer":
		n, ok := v.(json.Number)
		if !ok {
			return nil, wrong(where, "is a number")
		}
		x, err := n.Float64()
		if err != nil || !json.Valid([]byte(n)) || len(n) > 40 || math.Abs(x) > 1e30 {
			return nil, wrong(where, "is no number, or too large a one")
		}
		if f.Type == "integer" && x != math.Trunc(x) {
			return nil, wrong(where, "is a whole number")
		}
		return n, nil
	}
	if f.Format == formatFile {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, wrong(where, `is a file: {"%s": 1}, with the number that the upload was answered`, keyFile)
		}
		n, ok := m[keyFile].(json.Number)
		id, err := n.Int64()
		if !ok || err != nil {
			return nil, wrong(where, "has no %s of a file that was uploaded", keyFile)
		}
		return doc{keyFile: json.Number(strconv.FormatInt(id, 10))}, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, wrong(where, "is a string")
	}
	if strings.ContainsRune(s, 0) || len(s) > maxText {
		return nil, wrong(where, "is too long, or has a character that cannot be kept")
	}
	return f.normal(s, where)
}

func float(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	x, err := n.Float64()
	return x, err == nil
}

// normal is a string as it is kept: dates and times in the one form in which
// their order is that of the letters.
func (f *Field) normal(s, where string) (any, error) {
	if s == "" {
		return s, nil // a form's empty box; required asks for more
	}
	switch f.Format {
	case "date":
		if _, err := time.Parse(time.DateOnly, s); err != nil {
			return nil, wrong(where, "is a date like 2026-12-31")
		}
	case "time":
		t, err := time.Parse(time.TimeOnly, s)
		if err != nil {
			if t, err = time.Parse("15:04", s); err != nil {
				return nil, wrong(where, "is a time like 23:59:00")
			}
		}
		return t.Format(time.TimeOnly), nil
	case "date-time":
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return nil, wrong(where, "is a time like 2026-12-31T23:59:00Z")
		}
		return t.UTC().Truncate(time.Second).Format(time.RFC3339), nil
	case "email":
		if a, err := mail.ParseAddress(s); err != nil || a.Address != s {
			return nil, wrong(where, "is an email address")
		}
	case "uri":
		if u, err := url.Parse(s); err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
			return nil, wrong(where, "is a web address")
		}
	case "uuid":
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, wrong(where, "is a UUID")
		}
		return id.String(), nil
	}
	return s, nil
}

// patch puts a change into a record: groups are joined, everything else is
// replaced, and null takes away.
func patch(group *Field, record, change doc) {
	for key, v := range change {
		if v == nil {
			delete(record, key)
			continue
		}
		f := group.Properties[key]
		if m, ok := v.(doc); ok && f != nil && f.isGroup() {
			inside, _ := record[key].(doc)
			if inside == nil {
				inside = doc{}
			}
			patch(f, inside, m)
			record[key] = inside
			continue
		}
		record[key] = v
	}
}

func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case doc:
		return len(v) == 0
	}
	return false
}

func isSealed(v any) bool {
	m, ok := v.(doc)
	_, sealed := m[keySealed]
	return ok && sealed && len(m) == 1
}

// validate finds everything that is wrong with a record by a version of the
// schema.
func validate(group *Field, record doc, where string) []errValue {
	var found []errValue
	for _, name := range slices.Sorted(maps.Keys(group.Properties)) {
		f := group.Properties[name]
		here := strings.TrimPrefix(where+"/"+name, "/")
		v := record[strconv.Itoa(f.ID)]
		if isEmpty(v) {
			if slices.Contains(group.Required, name) {
				found = append(found, errValue{here, "is required"})
			}
			continue
		}
		if !isSealed(v) { // it was checked when it was written
			found = append(found, f.validate(v, here)...)
		}
	}
	return found
}

func (f *Field) validate(v any, where string) []errValue {
	say := func(format string, args ...any) []errValue {
		return []errValue{{where, fmt.Sprintf(format, args...)}}
	}
	switch v := v.(type) {
	case doc:
		if f.isGroup() {
			return validate(f, v, where)
		}
	case []any:
		if f.MinItems != nil && len(v) < *f.MinItems {
			return say("has at least %d", *f.MinItems)
		}
		if f.MaxItems != nil && len(v) > *f.MaxItems {
			return say("has at most %d", *f.MaxItems)
		}
		if f.Items == nil {
			return nil
		}
		var found []errValue
		for i, one := range v {
			found = append(found, f.Items.validate(one, fmt.Sprintf("%s/%d", where, i))...)
		}
		return found
	case json.Number:
		x, _ := v.Float64()
		if f.Minimum != nil && x < *f.Minimum {
			return say("is at least %g", *f.Minimum)
		}
		if f.Maximum != nil && x > *f.Maximum {
			return say("is at most %g", *f.Maximum)
		}
	case string:
		n := utf8.RuneCountInString(v)
		if f.MinLength != nil && n < *f.MinLength {
			return say("has at least %d characters", *f.MinLength)
		}
		if f.MaxLength != nil && n > *f.MaxLength {
			return say("has at most %d characters", *f.MaxLength)
		}
		if choices := f.choices(); len(choices) > 0 && !slices.Contains(choices, v) {
			return say("is not one of the choices")
		}
		if f.Pattern != "" {
			// The whole value, as people expect of a form.
			if re, err := regexp.Compile(`\A(?:` + f.Pattern + `)\z`); err != nil || !re.MatchString(v) {
				return say("does not have the form %s", f.Pattern)
			}
		}
	}
	return nil
}

// readOnly says whether a change is of a field that nobody writes, except with
// the value it has.
func readOnly(group *Field, before, after doc, where string) error {
	for _, name := range slices.Sorted(maps.Keys(group.Properties)) {
		f := group.Properties[name]
		key, here := strconv.Itoa(f.ID), strings.TrimPrefix(where+"/"+name, "/")
		if f.ReadOnly && !same(before[key], after[key]) {
			return wrong(here, "is read-only")
		}
		if f.isGroup() {
			was, _ := before[key].(doc)
			is, _ := after[key].(doc)
			if err := readOnly(f, was, is, here); err != nil {
				return err
			}
		}
	}
	return nil
}

func same(a, b any) bool {
	if isEmpty(a) && isEmpty(b) {
		return true
	}
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

// clone is a record that can be changed without changing the first.
func clone(d doc) doc {
	out := make(doc, len(d))
	for k, v := range d {
		if m, ok := v.(doc); ok {
			v = clone(m)
		}
		out[k] = v // a list is only ever replaced
	}
	return out
}

// value is what a record has at a place, nil when nothing.
func value(d doc, ids []string) any {
	var v any = d
	for _, id := range ids {
		m, ok := v.(doc)
		if !ok {
			return nil
		}
		v = m[id]
	}
	return v
}

func put(d doc, ids []string, v any) {
	for _, id := range ids[:len(ids)-1] {
		m, ok := d[id].(doc)
		if !ok {
			m = doc{}
			d[id] = m
		}
		d = m
	}
	d[ids[len(ids)-1]] = v
}

// text is a plain value in letters.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// opener turns a secret back; nil leaves secrets out.
type opener func(field int, sealed string) (any, error)

// render is a record as a caller sees it: by the names of their view.
func render(view *Field, record doc, open opener) (map[string]any, error) {
	out := map[string]any{}
	for name, f := range view.Properties {
		v, there := record[strconv.Itoa(f.ID)]
		if !there {
			continue
		}
		if f.Secret && isSealed(v) {
			if open == nil {
				continue
			}
			sealed, _ := v.(doc)[keySealed].(string)
			var err error
			if v, err = open(f.ID, sealed); err != nil {
				return nil, err
			}
		}
		shown, err := f.render(v, open)
		if err != nil {
			return nil, err
		}
		out[name] = shown
	}
	return out, nil
}

func (f *Field) render(v any, open opener) (any, error) {
	if f.masked {
		return masked(v), nil
	}
	switch v := v.(type) {
	case doc:
		if f.isGroup() {
			return render(f, v, open)
		}
	case []any:
		if f.Items == nil || !f.Items.isGroup() {
			return v, nil
		}
		out := make([]any, len(v))
		for i, one := range v {
			m, _ := one.(doc)
			shown, err := render(f.Items, m, open)
			if err != nil {
				return nil, err
			}
			out[i] = shown
		}
		return out, nil
	}
	return v, nil
}

// masked shows that there is a value, and of a longer one its last two
// characters.
func masked(v any) string {
	letters := []rune(text(v))
	if len(letters) < 6 {
		return "••••"
	}
	return "••••" + string(letters[len(letters)-2:])
}

// Trigger does something to a record when it is written, if its conditions
// hold. The form is GovStack's.
type Trigger struct {
	Conditions []TriggerCondition `json:"conditions,omitempty"`
	Actions    []TriggerAction    `json:"actions"`
}

// TriggerCondition compares a field, the trigger's own unless field says which.
// Gate is what joins it to the next: && or ||, from left to right.
type TriggerCondition struct {
	Field string `json:"field,omitempty"`
	Logic string `json:"logic"`
	Value any    `json:"value"`
	Gate  string `json:"gate,omitempty"`
}

// TriggerAction sets a field: to a text with other values in it (set-value), or
// to what it has with something before or after, or in other letters, or to what
// a script returns.
type TriggerAction struct {
	Type string `json:"type"`
	// Value is a text, or for javascript the body of a function (value, record).
	Value   string `json:"value,omitempty"`
	FieldID int    `json:"field_id,omitempty"`
}

var token = regexp.MustCompile(`\{([^{}]+)\}`)

const (
	tokenIndex = "indexNoByCode"
	tokenCode  = "code"
	tokenUUID  = "uuid"
	tokenYear  = "year"
	tokenDate  = "date"
)

func (t *Trigger) check(s *Schema, own at, f *Field) error {
	if len(t.Actions) == 0 {
		return errors.New("it has no actions")
	}
	for _, c := range t.Conditions {
		of := f
		if c.Field != "" {
			var a at
			if a, of = s.find(c.Field); of == nil || a.listed || !of.single() {
				return fmt.Errorf("%s is not a field with one value", c.Field)
			}
		}
		if c.Gate != "" && c.Gate != "&&" && c.Gate != "||" {
			return errors.New("a gate is && or ||")
		}
		if of.Secret {
			return errors.New("a condition cannot be about a secret")
		}
		if _, err := comparison(of, c.Logic, c.Value); err != nil {
			return err
		}
	}
	for _, a := range t.Actions {
		target := f
		if a.FieldID != 0 {
			p, ok := s.byID()[a.FieldID]
			if !ok || p.listed || !p.single() {
				return fmt.Errorf("field_id %d is not a field with one value", a.FieldID)
			}
			target = p.Field
		}
		switch a.Type {
		case "set-value":
			for _, m := range token.FindAllStringSubmatch(a.Value, -1) {
				if slices.Contains([]string{tokenIndex, tokenCode, tokenUUID, tokenYear, tokenDate}, m[1]) {
					continue
				}
				if p, from := s.find(m[1]); from == nil || p.listed || !from.single() || from.Secret && !target.Secret {
					return fmt.Errorf("%s in the value is nothing that can be put there", m[0])
				}
			}
		case "prefix", "suffix":
			if target.Type != "string" || a.Value == "" {
				return errors.New("a prefix or suffix is a text, on a string")
			}
		case "upper", "lower", "trim":
			if target.Type != "string" {
				return fmt.Errorf("%s is for strings", a.Type)
			}
		case actionScript:
			if strings.TrimSpace(a.Value) == "" {
				return errors.New("value is the script")
			}
			if _, err := compile(a.Value); err != nil {
				return err
			}
		default:
			return fmt.Errorf("action %q is not one of set-value, prefix, suffix, upper, lower, trim and javascript", a.Type)
		}
	}
	return nil
}

// maxText is how many bytes a text has at most.
const maxText = 100_000

// filled is a text with its {names} replaced by what put says. It stops, and
// reports false, when more than most bytes were put in.
func filled(text string, most int, put func(name string) string) (string, bool) {
	made := token.ReplaceAllStringFunc(text, func(t string) string {
		if most < 0 {
			return ""
		}
		v := put(t[1 : len(t)-1])
		most -= len(v)
		return v
	})
	return made, most >= 0
}

// numbering gives a record the next number of its database, once.
type numbering struct {
	code    string
	root    *Field // the record with what is a secret by now
	scripts *scripting
	next    func() (int64, error)
	mine    string
}

func (n *numbering) index() (string, error) {
	if n.mine == "" {
		i, err := n.next()
		if err != nil {
			return "", err
		}
		n.mine = strconv.FormatInt(i, 10)
	}
	return n.mine, nil
}

// secret reports whether a field is one by now, also when the version that a
// record is written by does not say so.
func (n *numbering) secret(id int) bool {
	p, ok := (&Schema{Properties: n.root.Properties}).byID()[id]
	return !ok || p.Secret
}

// tells reports whether a trigger would tell something of what became a secret
// by whether it runs. The version that made it one has no such trigger.
func (t *Trigger) tells(s *Schema, f *Field, n *numbering) bool {
	if !slices.ContainsFunc(t.Actions, func(a TriggerAction) bool { return !n.secret(cmp.Or(a.FieldID, f.ID)) }) {
		return false // it only changes secrets
	}
	return slices.ContainsFunc(t.Conditions, func(c TriggerCondition) bool {
		of := f
		if c.Field != "" {
			_, of = s.find(c.Field)
		}
		return of != nil && n.secret(of.ID)
	})
}

// trigger runs what the schema says is done to a record that is written.
func (s *Schema) trigger(record doc, n *numbering) error {
	return s.walk(func(a at, f *Field) error {
		for _, t := range f.Triggers {
			if t.tells(s, f, n) || !t.holds(s, a, f, record) {
				continue
			}
			for _, act := range t.Actions {
				where, target := a, f
				if act.FieldID != 0 {
					p := s.byID()[act.FieldID]
					where, target = p.at, p.Field
				}
				now := value(record, where.ids)
				if isSealed(now) {
					continue // it was done when the secret was written
				}
				if act.Type == actionScript {
					shown := now
					if n.secret(target.ID) {
						shown = nil
					}
					v, there, err := n.scripts.run(act.Value, where.name(), shown, plainRecord(n.root, record))
					if err == nil && there {
						if v, err = target.parse(v, where.name()); err == nil {
							put(record, where.ids, v)
						}
					}
					if err != nil {
						return err
					}
					continue
				}
				v, err := act.do(s, target, now, record, n)
				if err != nil {
					return err
				}
				if v != nil {
					if v, err = target.parse(v, where.name()); err != nil {
						return err
					}
					put(record, where.ids, v)
				}
			}
		}
		return nil
	})
}

func (t *Trigger) holds(s *Schema, a at, f *Field, record doc) bool {
	holds, gate := true, "&&"
	for _, c := range t.Conditions {
		where, of := a, f
		if c.Field != "" {
			where, of = s.find(c.Field)
		}
		test, err := comparison(of, c.Logic, c.Value)
		one := err == nil && test.holds(value(record, where.ids))
		if gate == "||" {
			holds = holds || one
		} else {
			holds = holds && one
		}
		gate = c.Gate
	}
	return holds
}

func (a TriggerAction) do(s *Schema, target *Field, now any, record doc, n *numbering) (any, error) {
	was, _ := now.(string)
	switch a.Type {
	case "prefix":
		if was == "" || strings.HasPrefix(was, a.Value) {
			return nil, nil
		}
		return a.Value + was, nil
	case "suffix":
		if was == "" || strings.HasSuffix(was, a.Value) {
			return nil, nil
		}
		return was + a.Value, nil
	case "upper":
		return strings.ToUpper(was), nil
	case "lower":
		return strings.ToLower(was), nil
	case "trim":
		return strings.TrimSpace(was), nil
	}
	var failed error
	made, fits := filled(a.Value, maxText, func(name string) string {
		switch name {
		case tokenIndex:
			i, err := n.index()
			failed = errors.Join(failed, err)
			return i
		case tokenCode:
			return n.code
		case tokenUUID:
			return uuid.NewString()
		case tokenYear:
			return strconv.Itoa(time.Now().Year())
		case tokenDate:
			return time.Now().Format(time.DateOnly)
		default:
			at, from := s.find(name)
			if n.secret(from.ID) && !n.secret(target.ID) {
				return ""
			}
			return text(value(record, at.ids))
		}
	})
	if failed != nil {
		return nil, failed
	}
	if !fits {
		return nil, invalid("a trigger makes a text that is too long")
	}
	switch target.Type {
	case "number", "integer":
		if made == "" {
			return nil, nil
		}
		return json.Number(made), nil
	case "boolean":
		return made == "true", nil
	}
	return made, nil
}
