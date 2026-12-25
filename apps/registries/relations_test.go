package main

import (
	"fmt"
	"strings"
	"testing"
)

const (
	companies = "/data/companies/1.0"
	holdings  = "/data/holdings/1.0"
)

// register makes three registries: companies, who holds what share of which, and
// vehicles with their owners. A holds B and C, B holds D, D holds A, and
// C has a vehicle with a second owner, B.
func (w *world) register() map[string]string {
	w.t.Helper()
	for code, schema := range map[string]string{
		"companies": `{"type":"object","properties":{"No":{"type":"string","primaryKey":true},"Name":{"type":"string"},"Head":{"type":"string","personalData":true}}}`,
		"vehicles":  `{"type":"object","properties":{"Plate":{"type":"string","primaryKey":true},"Make":{"type":"string"}}}`,
	} {
		w.do(201, "POST", "/v1/databases", `{"code":"`+code+`","name":"`+code+`","schema":`+schema+`}`)
		w.do(200, "POST", "/v1/databases/"+code+"/publish", `{}`)
	}
	w.relation(201, "holdings", "companies", "No", "companies", "No", `"Share":{"type":"number"},"Note":{"type":"string"}`)
	w.relation(201, "owners", "companies", "No", "vehicles", "Plate", `"Since":{"type":"string","format":"date"}`)
	id := map[string]string{}
	for _, no := range []string{"A", "B", "C", "D"} {
		id[no] = w.do(200, "POST", companies+"/create", `{"write":{"content":{"No":"`+no+`","Name":"Company `+no+`","Head":"Head of `+no+`"}}}`).str("content", keyRecord)
	}
	w.do(200, "POST", "/data/vehicles/1.0/create", `{"write":{"content":{"Plate":"1234УБА","Make":"Prius"}}}`)
	for _, line := range []string{"A B 60", "A C 100", "B D 51", "D A 10"} {
		f := strings.Fields(line)
		w.do(200, "POST", holdings+"/create", `{"write":{"content":{"From":"`+f[0]+`","To":"`+f[1]+`","Share":`+f[2]+`}}}`)
	}
	for _, owner := range []string{"C", "B"} {
		w.do(200, "POST", "/data/owners/1.0/create", `{"write":{"content":{"From":"`+owner+`","To":"1234УБА","Since":"2026-01-01"}}}`)
	}
	return id
}

func (w *world) relation(status int, code, from, fromField, to, toField, more string) {
	w.t.Helper()
	w.do(status, "POST", "/v1/databases", fmt.Sprintf(`{"code":%q,"name":%q,"schema":{"type":"object","required":["From","To"],"relation":{"from":"From","to":"To"},"uniques":[["From","To"]],"properties":{
		"From":{"type":"string","link":{"database":%q,"field":%q,"onDelete":"cascade"}},"To":{"type":"string","link":{"database":%q,"field":%q}},%s}}}`, code, code, from, fromField, to, toField, more))
	if status == 201 {
		w.do(200, "POST", "/v1/databases/"+code+"/publish", `{}`)
	}
}

// drawn is a set of lines as text.
func drawn(o object) string {
	var all []string
	for i := range o.len("lines") {
		all = append(all, o.str("lines", i, "from", "value")+">"+o.str("lines", i, "to", "value"))
	}
	return strings.Join(all, " ")
}

func (o object) nodes() string {
	var all []string
	for i := range o.len("records") {
		name := o.str("records", i, "content", "No") + o.str("records", i, "content", "Plate")
		all = append(all, fmt.Sprint(name, o.get("records", i, "distance")))
	}
	return strings.Join(all, " ")
}

func TestRelationsAreFollowed(t *testing.T) {
	w := newWorld(t)
	id := w.register()
	o := w.do(200, "GET", companies+"/A/related", "")
	if drawn(o) != "A>B A>C D>A" || o.nodes() != "A0 B1 C1 D1" || o.get("more") != false {
		t.Errorf("A is related: %s; %s", drawn(o), o.nodes())
	}
	if o.get("lines", 0, "content", "Share") != 60.0 || o.str("lines", 0, "database") != "holdings" || o.str("lines", 0, "to", "record") != id["B"] || o.str("lines", 2, "to", "record") != id["A"] {
		t.Errorf("the lines are %v", o.get("lines"))
	}
	o = w.do(200, "GET", companies+"/"+id["A"]+"/related?depth=2", "")
	if o.len("lines") != 6 || !strings.Contains(o.nodes(), "1234УБА2") || o.len("records") != 5 {
		t.Errorf("at two: %s; %s", drawn(o), o.nodes())
	}
	// Around a ring and back, each line once.
	if o := w.do(200, "GET", companies+"/A/related?depth=5&relation=holdings", ""); o.len("lines") != 4 || o.len("records") != 4 {
		t.Errorf("the ring is %s; %s", drawn(o), o.nodes())
	}
	if o := w.do(200, "GET", "/data/vehicles/1.0/1234УБА/related", ""); drawn(o) != "C>1234УБА B>1234УБА" {
		t.Errorf("the vehicle is of %s", drawn(o))
	}
	w.do(400, "GET", companies+"/A/related?depth=6", "")
	w.do(404, "GET", companies+"/Z/related", "")
	// Whose records were shown is in the log, each once.
	if n := w.count(`SELECT count(*) FROM log WHERE service = 'data-related' AND record_id = $1 AND action = 'read'`, id["B"]); n != 4 {
		t.Errorf("B was shown four times, and the log has %d", n)
	}

	// The integrity of links is that of any other: cascade, and restrict.
	w.do(409, "DELETE", companies+"/B/delete", "")
	w.do(409, "POST", holdings+"/create", `{"write":{"content":{"From":"A","To":"B"}}}`) // there is this line already
	w.do(400, "POST", holdings+"/create", `{"write":{"content":{"From":"A","To":"Z"}}}`)
}

func TestRelationsShowWhatIsGranted(t *testing.T) {
	w := newWorld(t)
	w.register()
	c, key := w.Key(permData)
	give := func(database, body string) {
		t.Helper()
		w.do(200, "PUT", "/v1/databases/"+database+"/grants/client:"+c.ID, body)
	}
	at := companies + "/A/related?depth=5"
	w.as(key, nil, 404, "GET", at, "")
	give("companies", `{"services":["data-related"],"fields":["No","Name"]}`)
	if o := w.read(w.as(key, nil, 200, "GET", at, "")); o.len("lines") != 0 || o.len("records") != 1 || o.get("records", 0, "content", "Head") != nil {
		t.Errorf("without the relations: %v", o)
	}
	// The lines, and not what is at their other ends: there it ends.
	give("holdings", `{"services":["data-list"],"fields":["From","To"],"filter":{"field":"Share","logic":">","value":20}}`)
	o := w.read(w.as(key, nil, 200, "GET", at, ""))
	if drawn(o) != "A>B A>C" || o.len("records") != 1 || o.get("lines", 0, "content", "Share") != nil || o.get("lines", 0, "to", "record") != nil {
		t.Errorf("with the lines: %v", o)
	}
	give("companies", `{"services":["data-related","data-read"],"fields":["No","Name"],"filter":{"field":"No","logic":"!=","value":"C"}}`)
	if o := w.read(w.as(key, nil, 200, "GET", at, "")); drawn(o) != "A>B A>C B>D" || o.nodes() != "A0 B1 D2" {
		t.Errorf("with the companies: %s; %s", drawn(o), o.nodes())
	}
	// An end that is masked is not told by its line.
	give("holdings", `{"services":["data-list"],"masked":["To"]}`)
	if o := w.read(w.as(key, nil, 200, "GET", at, "")); o.len("lines") != 0 {
		t.Errorf("with a masked end: %v", o)
	}
	// Nor does a line tell what is masked in the record that it leads to.
	give("owners", `{"services":["data-list"]}`)
	give("vehicles", `{"services":["data-read"],"masked":["Plate"]}`)
	if o := w.read(w.as(key, nil, 200, "GET", companies+"/B/related", "")); drawn(o) != "B>1234УБА" || o.len("records") != 1 || o.get("lines", 0, "to", "record") != nil {
		t.Errorf("with a masked number: %v", o)
	}
	give("vehicles", `{"services":["data-read"]}`)
	if o := w.read(w.as(key, nil, 200, "GET", companies+"/B/related", "")); o.nodes() != "B0 1234УБА1" {
		t.Errorf("without the mask: %v", o)
	}
}

func TestARelationHasTwoEnds(t *testing.T) {
	w := newWorld(t)
	w.register()
	schema := func(relation, required, link string) string {
		return `{"code":"x","name":"X","schema":{"type":"object","relation":` + relation + `,"required":` + required + `,"properties":{
			"From":{"type":"string","link":{"database":"companies","field":"No"}},"To":{"type":"string"` + link + `}}}}`
	}
	const link = `,"link":{"database":"companies","field":"No"}`
	for _, bad := range []string{
		schema(`{"from":"From","to":"Nothing"}`, `["From","To"]`, link),
		schema(`{"from":"From","to":"From"}`, `["From","To"]`, link),
		schema(`{"from":"From","to":"To"}`, `["From"]`, link),
		schema(`{"from":"From","to":"To"}`, `["From","To"]`, ""),
		schema(`{"from":"From","to":"To"}`, `["From","To"]`, `,"link":{"database":"companies","field":"No","onDelete":"orphan"}`),
	} {
		w.do(400, "POST", "/v1/databases", bad)
	}
	s := w.do(200, "GET", "/v1/databases/holdings/schema?version=1.0", "")
	delete(s, "relation")
	if o := w.do(200, "PUT", "/v1/databases/holdings/schema", string(encode(s))); o.str("changes", 0, "change") != "no longer a relation" {
		t.Errorf("the change is %v", o.get("changes"))
	}
	w.do(200, "POST", "/v1/databases/holdings/publish", `{}`)
	if o := w.do(200, "GET", companies+"/A/related", ""); o.len("lines") != 0 {
		t.Errorf("it is still followed: %v", o)
	}
}
