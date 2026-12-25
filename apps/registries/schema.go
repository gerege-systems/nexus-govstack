package main

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Schema says what a record of a database has. It is GovStack's: JSON Schema's
// words, with a number for each field and what a registry needs besides.
type Schema struct {
	Type           string            `json:"type"`
	Properties     map[string]*Field `json:"properties"`
	Required       []string          `json:"required,omitempty"`
	IncrementIndex int64             `json:"incrementIndex,omitempty"`
	// Uniques are sets of fields that no two records have the same values in.
	Uniques [][]string `json:"uniques,omitempty"`
	// Relation makes every record a line between two others.
	Relation *Relation `json:"relation,omitempty"`
}

// Field is one of a record's values. Which record it was, and with which
// version it was written, does not matter: a value is kept by the field's ID.
type Field struct {
	ID          int    `json:"id,omitempty"`
	Type        string `json:"type"`
	Format      string `json:"format,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Example     any    `json:"example,omitempty"`

	Properties map[string]*Field `json:"properties,omitempty"`
	Required   []string          `json:"required,omitempty"`
	Items      *Field            `json:"items,omitempty"`

	Enum      []string `json:"enum,omitempty"`
	Catalog   []Choice `json:"catalog,omitempty"`
	MinLength *int     `json:"minLength,omitempty"`
	MaxLength *int     `json:"maxLength,omitempty"`
	Minimum   *float64 `json:"minimum,omitempty"`
	Maximum   *float64 `json:"maximum,omitempty"`
	MinItems  *int     `json:"minItems,omitempty"`
	MaxItems  *int     `json:"maxItems,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	Accept    []string `json:"accept,omitempty"` // a file's media types

	PrimaryKey     bool `json:"primaryKey,omitempty"`
	Unique         bool `json:"unique,omitempty"`
	ReadOnly       bool `json:"readOnly,omitempty"`
	Secret         bool `json:"secret,omitempty"`
	PersonalData   bool `json:"personalData,omitempty"`
	PersonalDataID bool `json:"personalDataId,omitempty"`

	Mask     string    `json:"mask,omitempty"` // how a person's screen shows it
	Link     *Link     `json:"link,omitempty"`
	Triggers []Trigger `json:"triggers,omitempty"`

	// masked and partial are of a caller's view, never of a schema: the value is
	// shown only in part, or something in it is left out.
	masked, partial bool
}

// Choice is a line of a list of values.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Link is a field whose value is another database's.
type Link struct {
	Database string `json:"database"`
	Field    string `json:"field"`
	// OnDelete is what becomes of this record when the other is deleted:
	// restrict (the other cannot be), cascade (this one is too), or orphan,
	// which does not ask whether there is another at all.
	OnDelete string `json:"onDelete,omitempty"`
}

const (
	restrict = "restrict"
	cascade  = "cascade"
	orphan   = "orphan"

	maxFields = 500
	maxDepth  = 5
)

const (
	formatFile  = "file"
	formatPoint = "geo-point"
	formatJSON  = "json"
)

var formats = map[string][]string{
	"string": {"", "date", "time", "date-time", "email", "uri", "uuid", formatFile},
	"number": {""}, "integer": {""}, "boolean": {""}, "array": {""},
	"object": {"", formatPoint, formatJSON},
}

var fieldName = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{N}_ .-]{0,99}$`)

// isGroup reports whether a field is fields: an object that says what it has.
func (f *Field) isGroup() bool { return f.Type == "object" && f.Format == "" }

// root is the schema as if it were a field, for what goes through all of them.
func (s *Schema) root() *Field {
	return &Field{Type: "object", Properties: s.Properties, Required: s.Required}
}

// at is a field's place: its names and IDs from the top.
type at struct {
	names []string
	ids   []string
	// listed is true inside a list, where one record has many of the field.
	listed bool
}

func (a at) name() string { return strings.Join(a.names, "/") }

func (a at) in(name string, f *Field, listed bool) at {
	return at{append(slices.Clip(a.names), name), append(slices.Clip(a.ids), strconv.Itoa(f.ID)), a.listed || listed}
}

// walk calls fn for every field, groups before what is in them.
func (s *Schema) walk(fn func(a at, f *Field) error) error {
	return walk(at{}, s.root(), false, fn)
}

func walk(a at, group *Field, listed bool, fn func(at, *Field) error) error {
	for _, name := range slices.Sorted(maps.Keys(group.Properties)) {
		f := group.Properties[name]
		here := a.in(name, f, listed)
		if err := fn(here, f); err != nil {
			return err
		}
		inside, many := f, false
		if f.Type == "array" {
			inside, many = f.Items, true
		}
		if inside != nil && len(inside.Properties) > 0 {
			if err := walk(here, inside, many, fn); err != nil {
				return err
			}
		}
	}
	return nil
}

// find is the field with a name like Child/BirthDate, a leading slash or not.
func (s *Schema) find(name string) (at, *Field) {
	var a at
	group := s.root()
	var f *Field
	listed := false
	for _, step := range strings.Split(strings.TrimPrefix(name, "/"), "/") {
		if group == nil {
			return at{}, nil
		}
		if f = group.Properties[step]; f == nil {
			return at{}, nil
		}
		a = a.in(step, f, listed)
		group = f
		listed = f.Type == "array"
		if listed {
			group = f.Items
		}
	}
	return a, f
}

// number gives IDs to the fields that have none: the one a field of the same
// name and type had before, or the next. IDs that were given must be the
// database's own already, or new.
func (s *Schema) number(published []*Schema, draft *Schema, next int) (int, error) {
	used := map[int]string{}
	kinds := map[int]*Field{}
	for _, p := range published {
		_ = p.walk(func(_ at, f *Field) error { kinds[f.ID] = f; return nil })
	}
	if err := s.walk(func(a at, f *Field) error {
		if f.ID == 0 {
			return nil
		}
		if f.ID < 0 || f.ID > 1_000_000 {
			return fmt.Errorf("%s: an id is between 1 and 1000000", a.name())
		}
		if other, taken := used[f.ID]; taken {
			return fmt.Errorf("%s has the id of %s", a.name(), other)
		}
		if old := kinds[f.ID]; old != nil && !sameKind(old, f) {
			return fmt.Errorf("%s: a field keeps its type; for another type leave the id out, and it is a new field", a.name())
		}
		used[f.ID] = a.name()
		next = max(next, f.ID+1)
		return nil
	}); err != nil {
		return 0, err
	}
	err := s.walk(func(a at, f *Field) error {
		if f.ID != 0 {
			return nil
		}
		for _, before := range []*Schema{draft, last(published)} {
			if before == nil || f.ID != 0 {
				continue
			}
			if _, old := before.find(a.name()); old != nil && sameKind(old, f) && used[old.ID] == "" && (kinds[old.ID] == nil || sameKind(kinds[old.ID], f)) {
				f.ID = old.ID
			}
		}
		if f.ID == 0 {
			f.ID = next
			next++
		}
		used[f.ID] = a.name()
		return nil
	})
	return next, err
}

func last(all []*Schema) *Schema {
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}

func sameKind(a, b *Field) bool {
	if a.Type != b.Type || a.Format != b.Format {
		return false
	}
	return a.Items == nil || b.Items == nil || sameKind(a.Items, b.Items)
}

// check says what is wrong with a schema. It is called with the IDs in place.
func (s *Schema) check() error {
	if s.Type != "object" {
		return errors.New(`a schema's type is "object"`)
	}
	if len(s.Properties) == 0 {
		return errors.New("a schema has properties")
	}
	if s.IncrementIndex < 0 {
		return errors.New("incrementIndex is not negative")
	}
	if err := required(s.Required, s.Properties, "the schema"); err != nil {
		return err
	}
	count := 0
	if err := s.walk(func(a at, f *Field) error {
		if count++; count > maxFields {
			return fmt.Errorf("a schema has at most %d fields", maxFields)
		}
		if len(a.names) > maxDepth {
			return fmt.Errorf("%s is more than %d deep", a.name(), maxDepth)
		}
		if !fieldName.MatchString(a.names[len(a.names)-1]) {
			return fmt.Errorf("%q is no name for a field: letters, digits, spaces, dots, hyphens and underscores, at most 100", a.names[len(a.names)-1])
		}
		if err := f.check(s, a); err != nil {
			return fmt.Errorf("%s: %w", a.name(), err)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, set := range s.Uniques {
		if len(set) < 2 {
			return errors.New("uniques are sets of two fields or more; for one, the field is unique")
		}
		for _, name := range set {
			if a, f := s.find(name); f == nil || a.listed || !f.single() {
				return fmt.Errorf("uniques: %s is not a field with one value", name)
			}
		}
	}
	return s.Relation.check(s)
}

// single reports whether a field has one plain value.
func (f *Field) single() bool {
	return f.Type != "object" && f.Type != "array" && f.Format != formatFile
}

func required(names []string, in map[string]*Field, where string) error {
	for _, name := range names {
		if in[name] == nil {
			return fmt.Errorf("%s requires %s, which it does not have", where, name)
		}
	}
	return nil
}

func (f *Field) check(s *Schema, a at) error {
	known, ok := formats[f.Type]
	if !ok {
		return fmt.Errorf("type %q is not one of string, number, integer, boolean, object and array", f.Type)
	}
	if !slices.Contains(known, f.Format) {
		return fmt.Errorf("a %s has no format %q", f.Type, f.Format)
	}
	switch {
	case f.isGroup() && len(f.Properties) == 0:
		return fmt.Errorf("an object has properties, or the format %s for anything", formatJSON)
	case !f.isGroup() && (len(f.Properties) > 0 || len(f.Required) > 0):
		return errors.New("only an object has properties")
	case (f.Type == "array") != (f.Items != nil):
		return errors.New("an array has items, and nothing else has")
	case f.Type != "string" && (f.MinLength != nil || f.MaxLength != nil || f.Pattern != "" || len(f.Enum) > 0 || len(f.Catalog) > 0):
		return errors.New("lengths, patterns and lists of values are for strings")
	case f.Type != "number" && f.Type != "integer" && (f.Minimum != nil || f.Maximum != nil):
		return errors.New("minimum and maximum are for numbers")
	case f.Type != "array" && (f.MinItems != nil || f.MaxItems != nil):
		return errors.New("minItems and maxItems are for arrays")
	case len(f.Accept) > 0 && f.Format != formatFile:
		return errors.New("accept is for files")
	case len(f.Enum) > 0 && len(f.Catalog) > 0:
		return errors.New("a field has an enum or a catalog, not both")
	}
	if err := required(f.Required, f.Properties, "it"); err != nil {
		return err
	}
	if f.Pattern != "" {
		if len(f.Pattern) > 500 {
			return errors.New("the pattern is too long")
		}
		if _, err := regexp.Compile(f.Pattern); err != nil {
			return errors.New("the pattern is not a regular expression")
		}
	}
	for _, c := range f.Catalog {
		if c.Value == "" {
			return errors.New("a line of the catalog has a value")
		}
	}
	if i := f.Items; i != nil {
		if i.ID != 0 || i.Type == "array" || i.Format == formatFile || i.PrimaryKey || i.Unique || i.Secret || i.PersonalData || i.PersonalDataID || i.ReadOnly || i.Link != nil || len(i.Triggers) > 0 {
			return errors.New("items say only a type and its limits; the rest is said of the array")
		}
		if err := i.check(s, a); err != nil {
			return fmt.Errorf("items: %w", err)
		}
	}
	switch {
	case (f.PrimaryKey || f.Unique || f.PersonalDataID) && (a.listed || !f.single()):
		return errors.New("only a field with one value is a primary key, unique or a personalDataId")
	case f.Secret && (f.isGroup() || f.Format == formatFile):
		return errors.New("a secret is a value, not a group or a file; files are always encrypted")
	case f.Secret && (f.Link != nil || f.PrimaryKey):
		return errors.New("a secret is no link and no primary key")
	case f.ReadOnly && a.listed:
		return errors.New("a field in a list is not read-only on its own; the list can be")
	case len(f.Triggers) > 0 && (a.listed || !f.single()):
		return errors.New("only a field with one value has triggers")
	}
	if f.Link != nil {
		one := f
		if f.Type == "array" {
			one = f.Items
		}
		if f.Link.OnDelete == "" {
			f.Link.OnDelete = restrict
		}
		switch {
		case a.listed || !one.single():
			return errors.New("a link is a value, or a list of values, that is not in another list")
		case f.Link.Database == "" || f.Link.Field == "":
			return errors.New("a link has a database and a field there")
		case !slices.Contains([]string{restrict, cascade, orphan}, f.Link.OnDelete):
			return errors.New("onDelete is restrict, cascade or orphan")
		}
	}
	for i := range f.Triggers {
		if err := f.Triggers[i].check(s, a, f); err != nil {
			return fmt.Errorf("trigger %d: %w", i+1, err)
		}
	}
	return nil
}

// change is a difference between two versions, and what it does to those who
// use the older.
type change struct {
	Field    string `json:"field"`
	Change   string `json:"change"`
	Breaking bool   `json:"breaking"`
}

type placed struct {
	at
	*Field
	required bool
}

func (s *Schema) byID() map[int]placed {
	all := map[int]placed{}
	var visit func(a at, group *Field, listed bool)
	visit = func(a at, group *Field, listed bool) {
		for name, f := range group.Properties {
			here := a.in(name, f, listed)
			all[f.ID] = placed{here, f, slices.Contains(group.Required, name)}
			if f.Type == "array" {
				visit(here, f.Items, true)
			} else {
				visit(here, f, listed)
			}
		}
	}
	visit(at{}, s.root(), false)
	return all
}

// compare says what a new version changes. Breaking is what a system that
// writes or reads as before can trip over.
func compare(old, now *Schema) []change {
	was, is := old.byID(), now.byID()
	changes := []change{}
	say := func(p placed, breaking bool, format string, args ...any) {
		changes = append(changes, change{p.name(), fmt.Sprintf(format, args...), breaking})
	}
	for _, id := range slices.Sorted(maps.Keys(was)) {
		o := was[id]
		n, there := is[id]
		if !there {
			say(o, true, "removed")
			continue
		}
		if o.name() != n.name() {
			say(o, true, "renamed to %s", n.name())
		}
		if !o.required && n.required {
			say(n, true, "now required")
		}
		if o.required && !n.required {
			say(n, false, "no longer required")
		}
		if (n.PrimaryKey || n.Unique) && !o.PrimaryKey && !o.Unique {
			say(n, true, "now unique")
		}
		if n.Secret != o.Secret {
			say(n, n.Secret, "%s", map[bool]string{true: "now secret", false: "no longer secret"}[n.Secret])
		}
		if was, is := o.PersonalData || o.PersonalDataID, n.PersonalData || n.PersonalDataID; was != is {
			say(n, false, "%s", map[bool]string{true: "now personal data", false: "no longer personal data"}[is])
		}
		if n.ReadOnly && !o.ReadOnly {
			say(n, true, "now read-only")
		}
		if n.Link != nil && (o.Link == nil || *o.Link != *n.Link) && n.Link.OnDelete != orphan {
			say(n, true, "now has to be one of %s in %s", n.Link.Field, n.Link.Database)
		}
		limits(o.Field, n.Field, func(breaking bool, what string) { say(n, breaking, "%s", what) })
	}
	for _, id := range slices.Sorted(maps.Keys(is)) {
		if _, there := was[id]; !there {
			say(is[id], is[id].required, "%s", map[bool]string{true: "added, and required", false: "added"}[is[id].required])
		}
	}
	for _, set := range now.Uniques {
		if !slices.ContainsFunc(old.Uniques, func(o []string) bool { return slices.Equal(o, set) }) {
			changes = append(changes, change{strings.Join(set, " + "), "now unique together", true})
		}
	}
	if !sameRelation(old, now) {
		what := "no longer a relation"
		if now.Relation != nil {
			what = "a relation from " + now.Relation.From + " to " + now.Relation.To
		}
		changes = append(changes, change{"", what, false})
	}
	return changes
}

func limits(o, n *Field, say func(breaking bool, what string)) {
	atLeast := func(name string, a, b *int, sign int) {
		switch {
		case b == nil && a != nil:
			say(false, name+" removed")
		case b != nil && (a == nil || sign*(*b-*a) > 0):
			say(true, fmt.Sprintf("%s is now %d", name, *b))
		case b != nil && *b != *a:
			say(false, fmt.Sprintf("%s is now %d", name, *b))
		}
	}
	atLeast("minLength", o.MinLength, n.MinLength, 1)
	atLeast("maxLength", o.MaxLength, n.MaxLength, -1)
	atLeast("minItems", o.MinItems, n.MinItems, 1)
	atLeast("maxItems", o.MaxItems, n.MaxItems, -1)
	number := func(name string, a, b *float64, sign float64) {
		switch {
		case b == nil && a != nil:
			say(false, name+" removed")
		case b != nil && (a == nil || *b != *a):
			say(a == nil || sign*(*b-*a) > 0, fmt.Sprintf("%s is now %g", name, *b))
		}
	}
	number("minimum", o.Minimum, n.Minimum, 1)
	number("maximum", o.Maximum, n.Maximum, -1)
	if n.Pattern != o.Pattern {
		say(n.Pattern != "", "another pattern")
	}
	if !slices.Equal(o.Accept, n.Accept) {
		say(len(n.Accept) > 0, "takes other kinds of file")
	}
	before, after := o.choices(), n.choices()
	for _, c := range before {
		if len(after) > 0 && !slices.Contains(after, c) {
			say(true, c+" is no longer a choice")
		}
	}
	for _, c := range after {
		if !slices.Contains(before, c) {
			say(len(before) == 0, c+" is a choice")
			if len(before) == 0 {
				break
			}
		}
	}
	if o.Items != nil && n.Items != nil && !o.Items.isGroup() {
		limits(o.Items, n.Items, say)
	}
}

// choices are the values a field may have, nil when any.
func (f *Field) choices() []string {
	if len(f.Catalog) == 0 {
		return f.Enum
	}
	all := make([]string, len(f.Catalog))
	for i, c := range f.Catalog {
		all[i] = c.Value
	}
	return all
}

// storage is how records are kept, whichever version they were written with:
// every field there ever was, named by its ID, as the newest version with it
// has it.
func storage(versions []*Schema) *Field {
	root := &Field{Type: "object", Properties: map[string]*Field{}}
	for _, v := range versions {
		merge(root, v.root())
	}
	return root
}

func merge(into, group *Field) {
	for _, f := range group.Properties {
		key := strconv.Itoa(f.ID)
		kept := *f
		var had *Field
		if had = into.Properties[key]; had == nil {
			had = &Field{}
		}
		if f.isGroup() {
			kept.Properties = had.Properties
			if kept.Properties == nil {
				kept.Properties = map[string]*Field{}
			}
			merge(&kept, f)
		}
		if f.Items != nil && f.Items.isGroup() {
			items := *f.Items
			items.Properties = map[string]*Field{}
			if had.Items != nil && had.Items.Properties != nil {
				items.Properties = had.Items.Properties
			}
			merge(&items, f.Items)
			kept.Items = &items
		}
		into.Properties[key] = &kept
	}
}
