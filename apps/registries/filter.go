package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Filter is a condition on a record: a comparison, or several of them of which
// all or any hold.
type Filter struct {
	All   []Filter `json:"all,omitempty"`
	Any   []Filter `json:"any,omitempty"`
	Field string   `json:"field,omitempty"`
	Logic string   `json:"logic,omitempty"`
	Value any      `json:"value,omitempty"`
	// FieldID is what Field was when the filter was made, so that it still holds
	// when the field gets another name.
	FieldID int `json:"fieldId,omitempty"`
}

var logics = []string{"==", "!=", "<", "<=", ">", ">=", "contains", "exists"}

// compared is a comparison that fits its field.
type compared struct {
	logic string
	text  string
	num   float64
	kind  string // string, number, boolean or array
	want  any
}

func comparison(f *Field, logic string, v any) (compared, error) {
	c := compared{logic: logic, kind: f.Type}
	if c.kind == "integer" {
		c.kind = "number"
	}
	if !slices.Contains(logics, logic) {
		return c, fmt.Errorf("logic %q is not one of %s", logic, strings.Join(logics, ", "))
	}
	one := f
	switch {
	case logic == "exists":
		return c, nil
	case f.Type == "array":
		if one = f.Items; logic != "contains" || !one.single() {
			return c, errors.New("of a list there is only contains and exists")
		}
	case !f.single():
		return c, errors.New("of a group there is only exists")
	case logic == "contains" && f.Type != "string":
		return c, errors.New("contains is for strings and lists")
	case f.Type == "boolean" && logic != "==" && logic != "!=":
		return c, errors.New("a boolean is == or !=")
	}
	if n, ok := v.(float64); ok { // a filter that was read back from the database
		v = json.Number(strconv.FormatFloat(n, 'f', -1, 64))
	}
	if v == nil {
		v = ""
	}
	if v == "" && one.Type != "string" {
		if logic != "==" && logic != "!=" {
			return c, errors.New("the value is missing")
		}
		return c, nil // whether there is a value
	}
	want, err := one.parse(v, "the value")
	if err != nil {
		return c, err
	}
	c.want, c.text = want, text(want)
	c.num, _ = float(want)
	return c, nil
}

func (c compared) holds(v any) bool {
	switch {
	case c.logic == "exists":
		return !isEmpty(v)
	case c.kind == "array":
		l, _ := v.([]any)
		return slices.ContainsFunc(l, func(one any) bool { return same(one, c.want) })
	case c.logic == "==", c.logic == "!=":
		equal := text(v) == c.text
		if n, ok := float(v); ok && c.want != nil {
			equal = n == c.num
		}
		return equal == (c.logic == "==")
	case isEmpty(v):
		return false
	case c.logic == "contains":
		return strings.Contains(text(v), c.text)
	}
	order := strings.Compare(text(v), c.text)
	if n, ok := float(v); ok {
		order = 0
		if n < c.num {
			order = -1
		} else if n > c.num {
			order = 1
		}
	}
	switch c.logic {
	case "<":
		return order < 0
	case "<=":
		return order <= 0
	case ">":
		return order > 0
	}
	return order >= 0
}

// args collects the arguments of a query while it is written.
type args []any

func (a *args) add(v any) string {
	*a = append(*a, v)
	return "$" + strconv.Itoa(len(*a))
}

// sql is the comparison as a condition on a row of records.
func (c compared) sql(ids []string, a *args) string {
	path := a.add(ids) + "::text[]"
	letters := `coalesce(r.data #>> ` + path + `, '')`
	switch {
	case c.logic == "exists":
		return `coalesce(r.data #> ` + path + `, '""') NOT IN ('""', '[]', '{}', 'null')`
	case c.kind == "array":
		raw, _ := json.Marshal(c.want)
		return `coalesce(r.data #> ` + path + ` @> ` + a.add(string(raw)) + `::jsonb, false)`
	case c.logic == "contains":
		return `strpos(` + letters + `, ` + a.add(c.text) + `) > 0`
	}
	op := map[string]string{"==": "=", "!=": "<>"}[c.logic]
	if op == "" {
		op = c.logic
	}
	if c.kind == "number" && c.want != nil {
		cond := `(r.data #>> ` + path + `)::numeric ` + op + ` ` + a.add(c.text) + `::numeric`
		return `coalesce(` + cond + `, ` + strconv.FormatBool(op == "<>") + `)`
	}
	cond := letters + ` COLLATE "C" ` + op + ` ` + a.add(c.text)
	if op != "=" && op != "<>" {
		cond = `(` + letters + ` <> '' AND ` + cond + `)`
	}
	return cond
}

// bind checks a filter against the fields there are and notes which it is
// about.
func (f *Filter) bind(fields map[int]placed, depth int) error {
	kinds := 0
	for _, is := range []bool{f.All != nil, f.Any != nil, f.Field != "" || f.FieldID != 0} {
		if is {
			kinds++
		}
	}
	if kinds != 1 || depth > 5 || len(f.All)+len(f.Any) > 50 {
		return errors.New("a filter has all, any, or a field with logic and value")
	}
	for _, list := range [][]Filter{f.All, f.Any} {
		for i := range list {
			if err := list[i].bind(fields, depth+1); err != nil {
				return err
			}
		}
	}
	if f.All != nil || f.Any != nil {
		return nil
	}
	for id, p := range fields {
		if id != f.FieldID && (f.FieldID != 0 || p.name() != strings.TrimPrefix(f.Field, "/")) {
			continue
		}
		if p.listed || p.Secret {
			return fmt.Errorf("%s is a secret or inside a list, and cannot be filtered by", p.name())
		}
		f.FieldID, f.Field = id, p.name()
		_, err := comparison(p.Field, f.Logic, f.Value)
		return err
	}
	return fmt.Errorf("there is no field %s", f.Field)
}

// holds reports whether a record is one of the filter's. A field that is no
// more matches nothing: a filter that is no longer understood lets nobody in.
func (f *Filter) holds(fields map[int]placed, record doc) bool {
	switch {
	case f.All != nil:
		return !slices.ContainsFunc(f.All, func(one Filter) bool { return !one.holds(fields, record) })
	case f.Any != nil:
		return slices.ContainsFunc(f.Any, func(one Filter) bool { return one.holds(fields, record) })
	}
	p, ok := fields[f.FieldID]
	if !ok || p.Secret {
		return false
	}
	c, err := comparison(p.Field, f.Logic, f.Value)
	return err == nil && c.holds(value(record, p.ids))
}

func (f *Filter) sql(fields map[int]placed, a *args) string {
	join := func(list []Filter, with string) string {
		parts := make([]string, len(list))
		for i := range list {
			parts[i] = list[i].sql(fields, a)
		}
		return "(" + strings.Join(parts, with) + ")"
	}
	switch {
	case f.All != nil && len(f.All) == 0:
		return "true"
	case f.Any != nil && len(f.Any) == 0:
		return "false"
	case f.All != nil:
		return join(f.All, " AND ")
	case f.Any != nil:
		return join(f.Any, " OR ")
	}
	p, ok := fields[f.FieldID]
	if !ok || p.Secret {
		return "false"
	}
	c, err := comparison(p.Field, f.Logic, f.Value)
	if err != nil {
		return "false"
	}
	return c.sql(p.ids, a)
}
