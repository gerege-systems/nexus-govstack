package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Formulas are what an analyst writes: numbers, texts, the ids of fields,
// + - * / %, comparisons, AND, OR, NOT, and the functions below. They read values
// and change nothing, and they always end. What has no value makes no value:
// a sum with a field that is not filled in yet is not known.

const (
	maxFormula = 4000
	maxText    = 100_000
	dateLayout = "2006-01-02"
)

// expr is a formula that was read: one of a constant, a name, or an operation
// or function on others.
type expr struct {
	op    string // "", "name", an operator, or a function's name
	value any
	path  []string
	args  []*expr
}

type parser struct {
	tokens []token
	at     int
	depth  int
}

type token struct {
	kind string // number, text, name, op, end
	text string
	at   int
}

func parse(text string) (*expr, error) {
	if len(text) > maxFormula {
		return nil, errors.New("the formula is too long")
	}
	tokens, err := scan(text)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: tokens}
	e, err := p.or()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != "end" {
		return nil, fmt.Errorf("%q is not expected at %d", t.text, t.at+1)
	}
	return e, nil
}

func scan(text string) ([]token, error) {
	var out []token
	for i := 0; i < len(text); {
		c, size := utf8.DecodeRuneInString(text[i:])
		start := i
		switch {
		case unicode.IsSpace(c):
			i += size
			continue
		case c >= '0' && c <= '9':
			for i < len(text) && (text[i] >= '0' && text[i] <= '9' || text[i] == '.') {
				i++
			}
			out = append(out, token{"number", text[start:i], start})
			continue
		case c == '"' || c == '\'':
			var b strings.Builder
			i++
			for {
				if i >= len(text) {
					return nil, errors.New("a text has no closing quote")
				}
				if text[i] == byte(c) {
					i++
					break
				}
				if text[i] == '\\' && i+1 < len(text) {
					i++
				}
				b.WriteByte(text[i])
				i++
			}
			out = append(out, token{"text", b.String(), start})
			continue
		case c == '_' || c < utf8.RuneSelf && unicode.IsLetter(c):
			for i < len(text) && (text[i] == '_' || text[i] == '.' || text[i] >= '0' && text[i] <= '9' || text[i] < utf8.RuneSelf && unicode.IsLetter(rune(text[i]))) {
				i++
			}
			out = append(out, token{"name", text[start:i], start})
			continue
		}
		op := string(c)
		if two := text[i:min(i+2, len(text))]; slices.Contains([]string{"<=", ">=", "!=", "<>", "==", "&&", "||"}, two) {
			op = two
		} else if !strings.ContainsRune("+-*/%()<>=!,", c) {
			return nil, fmt.Errorf("%q is not expected at %d", op, i+1)
		}
		i += len(op)
		switch op {
		case "==":
			op = "="
		case "<>":
			op = "!="
		}
		out = append(out, token{"op", op, start})
	}
	return append(out, token{"end", "the end", len(text)}), nil
}

func (p *parser) peek() token { return p.tokens[p.at] }

// take is whether one of ops comes next, and goes past it.
func (p *parser) take(ops ...string) (string, bool) {
	t := p.peek()
	word := t.text
	if t.kind == "name" {
		word = strings.ToUpper(word)
	}
	if t.kind != "op" && t.kind != "name" || !slices.Contains(ops, word) {
		return "", false
	}
	p.at++
	return word, true
}

func (p *parser) binary(next func() (*expr, error), same map[string]string, ops ...string) (*expr, error) {
	left, err := next()
	if err != nil {
		return nil, err
	}
	for {
		op, ok := p.take(ops...)
		if !ok {
			return left, nil
		}
		right, err := next()
		if err != nil {
			return nil, err
		}
		if as := same[op]; as != "" {
			op = as
		}
		left = &expr{op: op, args: []*expr{left, right}}
	}
}

func (p *parser) or() (*expr, error) {
	if p.depth++; p.depth > 100 {
		return nil, errors.New("the formula has too many brackets")
	}
	defer func() { p.depth-- }()
	return p.binary(p.and, map[string]string{"||": "OR"}, "OR", "||")
}

func (p *parser) and() (*expr, error) {
	return p.binary(p.not, map[string]string{"&&": "AND"}, "AND", "&&")
}

// not is NOT of a whole comparison: NOT a = b is that they differ.
func (p *parser) not() (*expr, error) {
	if _, ok := p.take("NOT"); !ok {
		return p.compare()
	}
	if p.depth++; p.depth > 100 {
		return nil, errors.New("the formula has too many signs")
	}
	defer func() { p.depth-- }()
	e, err := p.not()
	return &expr{op: "NOT", args: []*expr{e}}, err
}

func (p *parser) compare() (*expr, error) {
	return p.binary(p.sum, nil, "=", "!=", "<", "<=", ">", ">=")
}
func (p *parser) sum() (*expr, error)     { return p.binary(p.product, nil, "+", "-") }
func (p *parser) product() (*expr, error) { return p.binary(p.unary, nil, "*", "/", "%") }

func (p *parser) unary() (*expr, error) {
	if op, ok := p.take("-", "!"); ok {
		if p.depth++; p.depth > 100 {
			return nil, errors.New("the formula has too many signs")
		}
		defer func() { p.depth-- }()
		e, err := p.unary()
		return &expr{op: map[string]string{"-": "minus", "!": "NOT"}[op], args: []*expr{e}}, err
	}
	return p.one()
}

func (p *parser) one() (*expr, error) {
	t := p.peek()
	p.at++
	switch {
	case t.kind == "number":
		n, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, fmt.Errorf("%s is not a number", t.text)
		}
		return &expr{value: n}, nil
	case t.kind == "text":
		return &expr{value: t.text}, nil
	case t.kind == "op" && t.text == "(":
		e, err := p.or()
		if err != nil {
			return nil, err
		}
		if _, ok := p.take(")"); !ok {
			return nil, errors.New("a bracket is not closed")
		}
		return e, nil
	case t.kind == "name":
		if _, call := p.take("("); call {
			return p.call(strings.ToUpper(t.text))
		}
		switch strings.ToUpper(t.text) {
		case "TRUE":
			return &expr{value: true}, nil
		case "FALSE":
			return &expr{value: false}, nil
		case "NULL":
			return &expr{}, nil
		}
		path := strings.Split(t.text, ".")
		if slices.Contains(path, "") {
			return nil, fmt.Errorf("%s is not a name", t.text)
		}
		return &expr{op: "name", path: path}, nil
	}
	p.at--
	return nil, fmt.Errorf("something is missing before %s", t.text)
}

func (p *parser) call(name string) (*expr, error) {
	f, known := functions[name]
	if !known {
		return nil, fmt.Errorf("there is no function %s", name)
	}
	e := &expr{op: name}
	if _, none := p.take(")"); !none {
		for {
			a, err := p.or()
			if err != nil {
				return nil, err
			}
			e.args = append(e.args, a)
			if _, more := p.take(","); more {
				continue
			}
			if _, done := p.take(")"); !done {
				return nil, fmt.Errorf("the bracket of %s is not closed", name)
			}
			break
		}
	}
	if len(e.args) < f.least || f.most >= 0 && len(e.args) > f.most {
		return nil, fmt.Errorf("%s takes other values than these", name)
	}
	return e, nil
}

// names are the values that a formula reads: their first part.
func (e *expr) names(found map[string]bool) {
	if e.op == "name" {
		found[e.path[0]] = true
	}
	for _, a := range e.args {
		a.names(found)
	}
}

// readAny is whether one of some formulas reads one of these names.
func readAny(names map[string]bool, formulas ...string) bool {
	found := map[string]bool{}
	for _, text := range formulas {
		if e, err := parse(text); text != "" && err == nil {
			e.names(found)
		}
	}
	for name := range found {
		if names[name] {
			return true
		}
	}
	return false
}

// scope is what a formula sees.
type scope struct {
	values map[string]any
	today  time.Time
	holds  map[string]bool // determinants that were worked out with these values
}

func (e *expr) eval(s scope) any {
	switch e.op {
	case "":
		return e.value
	case "name":
		var v any = s.values
		for _, part := range e.path {
			v = member(v, part)
		}
		return v
	case "AND":
		return truthy(e.args[0].eval(s)) && truthy(e.args[1].eval(s))
	case "OR":
		return truthy(e.args[0].eval(s)) || truthy(e.args[1].eval(s))
	case "NOT":
		return !truthy(e.args[0].eval(s))
	case "IF":
		if truthy(e.args[0].eval(s)) {
			return e.args[1].eval(s)
		}
		if len(e.args) == 3 {
			return e.args[2].eval(s)
		}
		return nil
	}
	args := make([]any, len(e.args))
	for i, a := range e.args {
		args[i] = a.eval(s)
	}
	if f, is := functions[e.op]; is {
		return f.do(s, args)
	}
	switch e.op {
	case "minus":
		return calculate(args, func(n []float64) float64 { return -n[0] })
	case "+":
		// Two texts are put together, as people expect.
		if a, ok := args[0].(string); ok {
			if _, number := numeric(a); !number {
				return joined("", args)
			}
		}
		return calculate(args, func(n []float64) float64 { return n[0] + n[1] })
	case "-":
		return calculate(args, func(n []float64) float64 { return n[0] - n[1] })
	case "*":
		return calculate(args, func(n []float64) float64 { return n[0] * n[1] })
	case "/":
		return calculate(args, func(n []float64) float64 { return n[0] / n[1] })
	case "%":
		return calculate(args, func(n []float64) float64 { return math.Mod(n[0], n[1]) })
	}
	return compareValues(e.op, args[0], args[1])
}

// member is a part of a value. Of a table it is the column.
func member(v any, name string) any {
	switch v := v.(type) {
	case map[string]any:
		return v[name]
	case []any:
		if n, err := strconv.Atoi(name); err == nil {
			if n >= 0 && n < len(v) {
				return v[n]
			}
			return nil
		}
		column := []any{}
		for _, row := range v {
			column = append(column, member(row, name))
		}
		return column
	}
	return nil
}

// calculate is nil when a number is missing or the result is none.
func calculate(args []any, do func([]float64) float64) any {
	n := make([]float64, len(args))
	for i, a := range args {
		var ok bool
		if n[i], ok = numeric(a); !ok {
			return nil
		}
	}
	return tidy(do(n))
}

// tidy takes away what binary fractions add: 0.1 + 0.2 is 0.3.
func tidy(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	if r := math.Round(f*1e9) / 1e9; math.Abs(f) < 1e6 {
		return r
	}
	return f
}

func numeric(v any) (float64, bool) {
	switch v := v.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	}
	return 0, false
}

func compareValues(op string, a, b any) bool {
	if op == "=" || op == "!=" {
		return equal(a, b) == (op == "=")
	}
	if isEmpty(a) || isEmpty(b) {
		return false
	}
	order := 0
	x, okX := numeric(a)
	y, okY := numeric(b)
	if okX && okY {
		order = cmp.Compare(x, y)
	} else {
		order = cmp.Compare(asText(a), asText(b)) // dates are in this order too
	}
	switch op {
	case "<":
		return order < 0
	case "<=":
		return order <= 0
	case ">":
		return order > 0
	}
	return order >= 0
}

func equal(a, b any) bool {
	if isEmpty(a) || isEmpty(b) {
		return isEmpty(a) && isEmpty(b)
	}
	if x, ok := numeric(a); ok {
		if y, ok := numeric(b); ok {
			return x == y
		}
	}
	return asText(a) == asText(b)
}

func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	case []any:
		return len(v) == 0
	}
	return false
}

func truthy(v any) bool {
	switch v := v.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		return v != "" && !strings.EqualFold(v, "false")
	}
	return !isEmpty(v)
}

func asText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case []any:
		parts := []string{}
		for _, one := range v {
			if t := asText(one); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, ", ")
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func asDate(v any) (time.Time, bool) {
	s, _ := v.(string)
	if len(s) > 10 {
		s = s[:10]
	}
	t, err := time.Parse(dateLayout, s)
	return t, err == nil
}

// years is how many whole years there are from one day to another.
func years(from, to time.Time) int {
	n := to.Year() - from.Year()
	if to.Month() < from.Month() || to.Month() == from.Month() && to.Day() < from.Day() {
		n--
	}
	return n
}

// flat is every value there is in args, also in lists.
func flat(args []any) []any {
	out := []any{}
	for _, a := range args {
		if l, is := a.([]any); is {
			out = append(out, flat(l)...)
		} else if !isEmpty(a) {
			out = append(out, a)
		}
	}
	return out
}

func numbers(args []any) []float64 {
	out := []float64{}
	for _, v := range flat(args) {
		if n, ok := numeric(v); ok {
			out = append(out, n)
		}
	}
	return out
}

func joined(between string, args []any) any {
	parts := []string{}
	for _, v := range flat(args) {
		parts = append(parts, asText(v))
	}
	return limited(strings.Join(parts, between))
}

func limited(s string) string {
	if len(s) > maxText {
		s = strings.ToValidUTF8(s[:maxText], "")
	}
	return s
}

type function struct {
	least, most int // most -1 is any number
	do          func(s scope, args []any) any
}

func ofNumbers(do func([]float64) float64) function {
	return function{1, -1, func(_ scope, args []any) any {
		n := numbers(args)
		if len(n) == 0 {
			return nil
		}
		return tidy(do(n))
	}}
}

func rounded(do func(float64) float64) function {
	return function{1, 2, func(_ scope, args []any) any {
		places := 0.0
		if len(args) == 2 {
			places, _ = numeric(args[1])
		}
		scale := math.Pow(10, math.Trunc(max(-9, min(9, places))))
		return calculate(args[:1], func(n []float64) float64 {
			// 1.005 is a little less than that in binary.
			at := n[0] * scale
			if near := math.Round(at*1e6) / 1e6; math.Abs(at) < 1e9 {
				at = near
			}
			return do(at) / scale
		})
	}}
}

func ofText(do func(string) string) function {
	return function{1, 1, func(_ scope, args []any) any {
		if isEmpty(args[0]) {
			return nil
		}
		return limited(do(asText(args[0])))
	}}
}

func shifted(do func(t time.Time, n int) time.Time) function {
	return function{2, 2, func(_ scope, args []any) any {
		t, ok := asDate(args[0])
		n, number := numeric(args[1])
		if !ok || !number || math.Abs(n) > 1e6 {
			return nil
		}
		return do(t, int(n)).Format(dateLayout)
	}}
}

var functions map[string]function

func init() {
	functions = map[string]function{
		"IF":      {2, 3, nil},
		"SUM":     ofNumbers(func(n []float64) float64 { return total(n) }),
		"MIN":     ofNumbers(slices.Min[[]float64]),
		"MAX":     ofNumbers(slices.Max[[]float64]),
		"AVG":     ofNumbers(func(n []float64) float64 { return total(n) / float64(len(n)) }),
		"MEDIAN":  ofNumbers(median),
		"COUNT":   {1, -1, func(_ scope, args []any) any { return float64(len(flat(args))) }},
		"CEILING": rounded(math.Ceil),
		"FLOOR":   rounded(math.Floor),
		"ROUND":   rounded(math.Round),
		"CONCAT":  {1, -1, func(_ scope, args []any) any { return joined("", args) }},
		"CONCAT_WS": {2, -1, func(_ scope, args []any) any {
			return joined(asText(args[0]), args[1:])
		}},
		"LEN": {1, 1, func(_ scope, args []any) any { return float64(utf8.RuneCountInString(asText(args[0]))) }},
		"REPLACE": {3, 3, func(_ scope, args []any) any {
			text, old, to := asText(args[0]), asText(args[1]), asText(args[2])
			if old == "" || len(text)+strings.Count(text, old)*len(to) > 2*maxText {
				return text
			}
			return limited(strings.ReplaceAll(text, old, to))
		}},
		"UPPER_CASE": ofText(strings.ToUpper),
		"LOWER_CASE": ofText(strings.ToLower),
		"CONTAINS": {2, 2, func(_ scope, args []any) any {
			if l, is := args[0].([]any); is {
				return slices.ContainsFunc(l, func(v any) bool { return equal(v, args[1]) })
			}
			return !isEmpty(args[1]) && strings.Contains(strings.ToLower(asText(args[0])), strings.ToLower(asText(args[1])))
		}},
		"EMPTY": {1, 1, func(_ scope, args []any) any { return len(flat(args)) == 0 }},
		"TODAY": {0, 0, func(s scope, _ []any) any { return s.today.Format(dateLayout) }},
		"YEAR": {1, 1, func(_ scope, args []any) any {
			if t, ok := asDate(args[0]); ok {
				return float64(t.Year())
			}
			return nil
		}},
		"AGE": {1, 2, func(s scope, args []any) any {
			to := s.today
			if len(args) == 2 {
				at, ok := asDate(args[1])
				if !ok {
					return nil
				}
				to = at
			}
			if from, ok := asDate(args[0]); ok {
				return float64(years(from, to))
			}
			return nil
		}},
		"DAYS": {2, 2, func(_ scope, args []any) any {
			from, a := asDate(args[0])
			to, b := asDate(args[1])
			if !a || !b {
				return nil
			}
			return math.Round(to.Sub(from).Hours() / 24)
		}},
		"ADD_DAYS":   shifted(func(t time.Time, n int) time.Time { return t.AddDate(0, 0, n) }),
		"ADD_MONTHS": shifted(func(t time.Time, n int) time.Time { return t.AddDate(0, n, 0) }),
		"ADD_YEARS":  shifted(func(t time.Time, n int) time.Time { return t.AddDate(n, 0, 0) }),
	}
}

func total(n []float64) float64 {
	sum := 0.0
	for _, v := range n {
		sum += v
	}
	return sum
}

func median(n []float64) float64 {
	slices.Sort(n)
	if half := len(n) / 2; len(n)%2 == 1 {
		return n[half]
	} else {
		return (n[half-1] + n[half]) / 2
	}
}

// formula is the value of a text that was checked when it was published. One
// that cannot be read has no value.
func formula(text string, s scope) any {
	e, err := parse(text)
	if err != nil {
		return nil
	}
	return e.eval(s)
}

// filled is a text with the formulas in its braces worked out. escape is for
// what they give.
func filled(text string, s scope, escape func(string) string) string {
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(text, "{")
		b.WriteString(before)
		if !found {
			return b.String()
		}
		inside, after, closed := strings.Cut(rest, "}")
		if !closed {
			b.WriteString("{" + rest)
			return b.String()
		}
		v := asText(formula(inside, s))
		if escape != nil {
			v = escape(v)
		}
		b.WriteString(v)
		text = after
	}
}

// holes are the formulas in a text's braces.
func holes(text string) []string {
	var out []string
	for {
		_, rest, found := strings.Cut(text, "{")
		if !found {
			return out
		}
		inside, after, closed := strings.Cut(rest, "}")
		if !closed {
			return out
		}
		out = append(out, inside)
		text = after
	}
}

// escapePath keeps a value inside its part of an address.
func escapePath(s string) string {
	if strings.Trim(s, ".") == "" {
		return strings.ReplaceAll(s, ".", "%2E")
	}
	return url.PathEscape(s)
}
