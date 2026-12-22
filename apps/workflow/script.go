package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"runtime/metrics"
	"slices"
	"strings"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

// Scripts and expressions are JavaScript, run inside the block by an interpreter
// that has no files, network or modules. Whoever may publish a process may run
// them, so a limit here is against a mistake and not against an enemy.
const (
	scriptTime   = time.Second
	scriptMemory = 256 << 20
	maxText      = 100_000
)

// thrown is an error with a code, which a boundary event can catch.
type thrown struct{ Code, Message string }

func (t thrown) Error() string {
	if t.Message == "" {
		return t.Code
	}
	return t.Code + ": " + t.Message
}

func program(source string) (*goja.Program, error) {
	if len(source) > maxText {
		return nil, errors.New("it is too long")
	}
	ast, err := goja.Parse("", source, parser.WithDisableSourceMaps)
	if err != nil {
		return nil, errors.New(strings.TrimPrefix(err.Error(), "SyntaxError: "))
	}
	return goja.CompileAST(ast, false)
}

func expressionOf(text string) string {
	text = strings.TrimPrefix(strings.TrimSpace(text), "=")
	// As other engines write a condition.
	if inner, ok := strings.CutPrefix(text, "${"); ok && strings.HasSuffix(inner, "}") {
		text = strings.TrimSuffix(inner, "}")
	}
	return "(" + text + "\n)"
}

func compiles(text string) error { _, err := program(expressionOf(text)); return err }

func scriptOf(text string) string { return "(function(){" + text + "\n})()" }

func compilesScript(text string) error { _, err := program(scriptOf(text)); return err }

// run runs source with vars, and more under their own names. It answers the
// value, and vars as they are after it.
func run(source string, vars, more map[string]any) (any, map[string]any, error) {
	p, err := program(source)
	if err != nil {
		return nil, nil, thrown{"SCRIPT", err.Error()}
	}
	vm := goja.New()
	vm.SetMaxCallStackSize(1000)
	parse := func(v any) (goja.Value, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		parse, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
		return parse(goja.Undefined(), vm.ToValue(string(raw)))
	}
	all, err := parse(vars)
	if err != nil {
		return nil, nil, err
	}
	for name := range vars {
		if valueName.MatchString(name) && vm.Get(name) == nil {
			_ = vm.Set(name, all.ToObject(vm).Get(name))
		}
	}
	for name, v := range more {
		value, err := parse(v)
		if err != nil {
			return nil, nil, err
		}
		_ = vm.Set(name, value)
	}
	_ = vm.Set("vars", all)

	done := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		watch(vm, done)
	}()
	defer func() { close(done); <-watched }()
	value, err := vm.RunProgram(p)
	if err != nil {
		return nil, nil, scriptError(vm, err)
	}
	write := func(v goja.Value) (out any, err error) {
		if v == nil || goja.IsUndefined(v) {
			return nil, nil
		}
		stringify, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
		text, err := stringify(goja.Undefined(), v)
		if err != nil {
			return nil, scriptError(vm, err)
		}
		if goja.IsUndefined(text) {
			return nil, nil
		}
		return out, json.Unmarshal([]byte(text.String()), &out)
	}
	answer, err := write(value)
	if err != nil {
		return nil, nil, err
	}
	after, err := write(vm.Get("vars"))
	if err != nil {
		return nil, nil, err
	}
	changed, ok := after.(map[string]any)
	if !ok {
		return nil, nil, thrown{"SCRIPT", "vars is no longer an object"}
	}
	return answer, changed, nil
}

func watch(vm *goja.Runtime, done chan struct{}) {
	heap := func() uint64 {
		s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		metrics.Read(s)
		return s[0].Value.Uint64()
	}
	before, end := heap(), time.After(scriptTime)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-end:
			vm.Interrupt("it took longer than a second")
			return
		case <-tick.C:
			if now := heap(); now > before && now-before > scriptMemory {
				vm.Interrupt("it took too much memory")
				return
			}
		}
	}
}

// scriptError keeps the code of what a script threw: throw {code: "NO_MONEY"}.
func scriptError(vm *goja.Runtime, err error) error {
	var ex *goja.Exception
	if errors.As(err, &ex) {
		if o, ok := ex.Value().(*goja.Object); ok {
			if code := o.Get("code"); code != nil && !goja.IsUndefined(code) {
				message := ""
				if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
					message = m.String()
				}
				return thrown{cut(code.String(), 100), cut(message, 500)}
			}
		}
		return thrown{"SCRIPT", cut(ex.Value().String(), 500)}
	}
	var stopped *goja.InterruptedError
	if errors.As(err, &stopped) {
		return thrown{"SCRIPT", fmt.Sprint(stopped.Value())}
	}
	return thrown{"SCRIPT", cut(err.Error(), 500)}
}

func cut(s string, n int) string {
	return strings.ToValidUTF8(s[:min(len(s), n)], "")
}

// evaluate is the value of an expression.
func evaluate(text string, vars, more map[string]any) (any, error) {
	if vars == nil {
		vars = map[string]any{}
	}
	v, _, err := run(expressionOf(text), vars, more)
	return v, err
}

// textual is a text that is an expression when it begins with =.
func textual(text string, vars map[string]any) (string, error) {
	e, is := strings.CutPrefix(text, "=")
	if !is {
		return text, nil
	}
	v, err := evaluate(e, vars, nil)
	return asText(v), err
}

func asText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	raw, _ := json.Marshal(v)
	return string(raw)
}

func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	}
	return true
}

// changes are the values that are new or different, and the names that are gone.
func changes(before, after map[string]any) (set map[string]any, gone []string) {
	set = map[string]any{}
	for name, v := range after {
		if old, there := before[name]; !there || !reflect.DeepEqual(old, v) {
			set[name] = v
		}
	}
	for name := range before {
		if _, there := after[name]; !there {
			gone = append(gone, name)
		}
	}
	slices.Sort(gone)
	return set, gone
}

func clone(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return maps.Clone(m)
}
