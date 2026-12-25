package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime/metrics"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

// A trigger can work out a value in JavaScript. It runs inside the block, by an
// interpreter that has no files, network or modules. Whoever may publish a
// database may then run programs here: the limits are against a mistake and
// not against an enemy, so a block runs scripts only when it is set up to.
const (
	actionScript = "javascript"

	maxScript    = 10_000
	scriptTime   = 250 * time.Millisecond // for one
	scriptsTime  = 5 * time.Second        // for all that one request sets off
	scriptMemory = 128 << 20
)

// scripting is what the triggers of one request may still use.
type scripting struct {
	on   bool
	left time.Duration
}

func (g *registries) scripting() *scripting { return &scripting{g.scripts, scriptsTime} }

var errNoScripts = conflict("NO_SCRIPTS", "a trigger is in JavaScript, and this block does not run any: REGISTRIES_SCRIPTS")

// The compiled scripts of published schemas, by their text.
var (
	programsMu sync.Mutex
	programs   = map[string]*goja.Program{}
)

// compile takes the body of a function. A value is what it returns.
func compile(source string) (*goja.Program, error) {
	programsMu.Lock()
	defer programsMu.Unlock()
	if p := programs[source]; p != nil {
		return p, nil
	}
	if len(source) > maxScript {
		return nil, fmt.Errorf("a script has at most %d bytes", maxScript)
	}
	ast, err := goja.Parse("", "(function(value,record){"+source+"\n})", parser.WithDisableSourceMaps)
	if err != nil {
		return nil, errors.New("the script: " + strings.TrimPrefix(err.Error(), "SyntaxError: "))
	}
	// Only a function: "})(); (function(){" would be more.
	if len(ast.Body) != 1 {
		return nil, errors.New("the script is the body of one function")
	}
	p, err := goja.CompileAST(ast, true)
	if err != nil {
		return nil, errors.New("the script: " + err.Error())
	}
	if len(programs) >= 1000 {
		clear(programs)
	}
	programs[source] = p
	return p, nil
}

// refused is what a script threw, or how it failed: the record is not written.
func refused(field, why string) error {
	return problem{status: http.StatusBadRequest, code: "INVALID", message: field + ": " + why, details: []errValue{{field, why}}}
}

// run answers what a script returns; nothing leaves the field as it is.
func (s *scripting) run(source, field string, value any, record map[string]any) (out any, there bool, err error) {
	if s == nil || !s.on {
		return nil, false, errNoScripts
	}
	p, err := compile(source)
	if err != nil {
		return nil, false, refused(field, err.Error())
	}
	if s.left <= 0 {
		return nil, false, problem{status: http.StatusUnprocessableEntity, code: "TOO_SLOW", message: "the scripts of the triggers take too long: write fewer records at once"}
	}
	began := time.Now()
	defer func() { s.left -= time.Since(began) }()

	vm := goja.New()
	vm.SetMaxCallStackSize(500)
	done, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		watch(vm, done, min(scriptTime, s.left))
	}()
	defer func() { close(done); <-watched }()

	fail := func(err error) error {
		var ex *goja.Exception
		var stopped *goja.InterruptedError
		switch {
		case errors.As(err, &stopped):
			return refused(field, fmt.Sprint("the script was stopped: ", stopped.Value()))
		case errors.As(err, &ex):
			return refused(field, short(ex.Value().String()))
		}
		return refused(field, short(err.Error()))
	}
	parse, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
	stringify, _ := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("stringify"))
	given := make([]goja.Value, 2)
	for i, v := range []any{value, record} {
		if given[i], err = parse(goja.Undefined(), vm.ToValue(string(encode(v)))); err != nil {
			return nil, false, err
		}
	}
	made, err := vm.RunProgram(p)
	if err != nil {
		return nil, false, fail(err)
	}
	call, _ := goja.AssertFunction(made)
	result, err := call(goja.Undefined(), given...)
	if err != nil {
		return nil, false, fail(err)
	}
	if goja.IsUndefined(result) {
		return nil, false, nil
	}
	text, err := stringify(goja.Undefined(), result)
	if err != nil {
		return nil, false, fail(err)
	}
	if goja.IsUndefined(text) {
		return nil, false, refused(field, "the script returned something that is no value")
	}
	d := json.NewDecoder(bytes.NewReader([]byte(text.String())))
	d.UseNumber()
	return out, true, d.Decode(&out)
}

func short(s string) string { return strings.ToValidUTF8(s[:min(len(s), 300)], "") }

func watch(vm *goja.Runtime, done chan struct{}, limit time.Duration) {
	heap := func() uint64 {
		s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		metrics.Read(s)
		return s[0].Value.Uint64()
	}
	before, end := heap(), time.After(limit)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-end:
			vm.Interrupt("it takes too long")
			return
		case <-tick.C:
			if now := heap(); now > before && now-before > scriptMemory {
				vm.Interrupt("it takes too much memory")
				return
			}
		}
	}
}

// plainRecord is what a script sees of a record: by names, without secrets and
// files.
func plainRecord(group *Field, record doc) map[string]any {
	out := map[string]any{}
	for name, f := range group.Properties {
		v, there := record[fmt.Sprint(f.ID)]
		if !there || f.Secret || f.Format == formatFile || isSealed(v) {
			continue
		}
		switch inside := v.(type) {
		case doc:
			if f.isGroup() {
				out[name] = plainRecord(f, inside)
				continue
			}
		case []any:
			if f.Items != nil && f.Items.isGroup() {
				lines := make([]any, len(inside))
				for i, one := range inside {
					m, _ := one.(doc)
					lines[i] = plainRecord(f.Items, m)
				}
				out[name] = lines
				continue
			}
		}
		out[name] = v
	}
	return out
}

// scripted reports whether a trigger of the schema is a script.
func (s *Schema) scripted() bool {
	for p := range valuesOf(s.byID()) {
		for _, t := range p.Triggers {
			for _, a := range t.Actions {
				if a.Type == actionScript {
					return true
				}
			}
		}
	}
	return false
}
