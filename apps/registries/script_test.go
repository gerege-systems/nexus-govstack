package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// scripted makes a published database whose field Out is worked out by a script.
func (w *world) scripted(status int, code, script, more string) object {
	w.t.Helper()
	return w.do(status, "POST", "/v1/databases", fmt.Sprintf(`{"code":%q,"name":"Scripts","schema":{"type":"object","properties":{"Number":{"type":"string"},"Amount":{"type":"number"},"Pin":{"type":"string","secret":true},
		"Child":{"type":"object","properties":{"Born":{"type":"string","format":"date"}}},
		"Out":{"type":%s,"triggers":[{"actions":[{"type":"javascript","value":%s}]}]}}}}`, code, more, encode(script)))
}

func TestATriggerRunsAScript(t *testing.T) {
	w := newWorld(t)
	w.scripted(400, "bad", `return (`, `"string"`)
	w.scripted(400, "bad", `}); while(true){}; (function(){`, `"string"`)
	w.scripted(400, "bad", ` `, `"string"`)
	w.scripted(201, "taxes", `
		if (record.Number && record.Number.length !== 7) throw "the number has 7 digits";
		if (record.Pin !== undefined) return "a secret is seen";
		if (record.Amount === undefined) return;
		return Math.round(record.Amount * 10) / 100 + (record.Child ? 1 : 0);`, `"number"`)
	w.do(200, "PUT", "/v1/databases/taxes/key", `{}`)
	w.do(200, "POST", "/v1/databases/taxes/publish", `{}`)
	const taxes = "/data/taxes/1.0"
	if o := w.do(200, "POST", taxes+"/create", `{"write":{"content":{"Number":"1234567","Amount":125.5,"Pin":"9","Child":{"Born":"2026-01-01"}}}}`); o.get("content", "Out") != 13.55 {
		t.Errorf("worked out %v", o)
	}
	if o := w.do(200, "POST", taxes+"/create", `{"write":{"content":{"Number":"1234567"}}}`); o.get("content", "Out") != nil {
		t.Errorf("nothing leaves it as it is: %v", o)
	}
	if o := w.do(400, "POST", taxes+"/create", `{"write":{"content":{"Number":"12"}}}`); o.str("details", 0, "field") != "Out" || o.str("details", 0, "message") != "the number has 7 digits" {
		t.Errorf("a script refuses: %v", o)
	}
	if o := w.do(200, "POST", taxes+"/validate", `{"write":{"content":{"Number":"12"}}}`); o.get("valid") != false {
		t.Errorf("validate says %v", o)
	}

	// What a script returns has to fit its field, and nothing in it goes outside.
	for i, script := range []string{`return "text"`, `return {}`, `return function(){}`, `return require("fs")`, `return fetch("http://localhost")`, `for(;;){}`, `var a=[]; for(;;) a.push("x".repeat(1e5)+a.length)`, `return (function f(){return f()})()`} {
		code := fmt.Sprint("wrong", i)
		w.scripted(201, code, script, `"number"`)
		w.do(200, "PUT", "/v1/databases/"+code+"/key", `{}`)
		w.do(200, "POST", "/v1/databases/"+code+"/publish", `{}`)
		began := time.Now()
		o := w.do(400, "POST", "/data/"+code+"/1.0/create", `{"write":{"content":{"Number":"1"}}}`)
		if took := time.Since(began); took > 3*time.Second || !strings.HasPrefix(o.str("error"), "Out: ") {
			t.Errorf("%s: %v after %v", script, o, took)
		}
	}

	// All scripts of one request have a time together.
	if _, _, err := (&scripting{on: true}).run(`return 1`, "Out", nil, nil); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("without time left: %v", err)
	}

	// A block that was not set up for them runs none.
	w.g.scripts = false
	w.do(409, "POST", taxes+"/create", `{"write":{"content":{"Number":"1234567"}}}`)
	w.scripted(201, "later", `return 1`, `"number"`)
	w.do(200, "PUT", "/v1/databases/later/key", `{}`)
	if o := w.do(409, "POST", "/v1/databases/later/publish", `{}`); o.str("code") != "NO_SCRIPTS" {
		t.Errorf("published: %v", o)
	}
}

func TestAScriptDoesNotSeeWhatBecameASecret(t *testing.T) {
	w := newWorld(t)
	schema := func(pin string) string {
		return `{"type":"object","properties":{"Pin":{"type":"string"` + pin + `},"Out":{"type":"string","triggers":[{"actions":[{"type":"javascript","value":"return String(record.Pin)"}]}]}}}`
	}
	w.do(201, "POST", "/v1/databases", `{"code":"pins","name":"Pins","schema":`+schema("")+`}`)
	w.do(200, "PUT", "/v1/databases/pins/key", `{}`)
	w.do(200, "POST", "/v1/databases/pins/publish", `{}`)
	const content = `{"write":{"content":{"Pin":"1234"}}}`
	if o := w.do(200, "POST", "/data/pins/1.0/create", content); o.str("content", "Out") != "1234" {
		t.Errorf("before: %v", o)
	}
	w.do(200, "PUT", "/v1/databases/pins/schema", schema(`,"secret":true`))
	w.do(200, "POST", "/v1/databases/pins/publish", `{"acceptBreaking":true}`)
	for _, version := range []string{"1.0", "2.0"} {
		if o := w.do(200, "POST", "/data/pins/"+version+"/create", content); o.str("content", "Out") != "undefined" {
			t.Errorf("by version %s: %v", version, o)
		}
	}
	// Nor does it return more than a text may be.
	w.scripted(201, "long", `return "a".repeat(100001)`, `"string"`)
	w.do(200, "PUT", "/v1/databases/long/key", `{}`)
	w.do(200, "POST", "/v1/databases/long/publish", `{}`)
	w.do(400, "POST", "/data/long/1.0/create", `{"write":{"content":{"Number":"1"}}}`)
}
