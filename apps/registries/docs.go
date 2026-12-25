package main

import (
	"maps"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// databaseOpenAPI describes the services of one database, as whoever asks may
// use them: with the names of its fields, what they mean and an example.
func (g *registries) databaseOpenAPI(r request) (any, error) {
	var out any
	err := pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		u, err := g.using(r, tx, "data-schema")
		if err != nil {
			return err
		}
		all, err := g.services(r, tx, u.d.ID)
		if err != nil {
			return err
		}
		base := "/data/" + u.d.Code + "/" + u.v.Version
		paths := map[string]map[string]any{}
		for _, name := range slices.Sorted(maps.Keys(all)) {
			s := all[name]
			a, err := g.allowed(r, tx, u.d, name)
			if err != nil {
				return err
			}
			if a == nil || s.Deleted || !s.Visible && !r.admin || a.Subject == subjectAnyone && writes(s.Kind) {
				continue
			}
			view := a.view(s.of(u.root, false))
			path, method, op := operation(s, view)
			if s.Description != "" {
				op["description"] = s.Description
			}
			op["operationId"] = s.Name
			op["responses"].(map[string]any)["default"] = map[string]any{"description": "Something is wrong", "content": jsonOf(map[string]any{"$ref": "#/components/schemas/Error"})}
			if paths[base+path] == nil {
				paths[base+path] = map[string]any{}
			}
			paths[base+path][method] = op
		}
		out = map[string]any{
			"openapi": "3.1.0",
			"info":    map[string]any{"title": u.d.Name, "version": u.v.Version, "description": u.d.Description},
			"paths":   paths,
			"components": map[string]any{
				"securitySchemes": map[string]any{"key": map[string]any{"type": "http", "scheme": "bearer"}},
				"schemas": map[string]any{"Error": map[string]any{"type": "object", "required": []string{"error", "code"},
					"properties": map[string]any{"error": kindOf("string"), "code": kindOf("string")}}},
			},
			"security": []any{map[string]any{"key": []string{}}},
		}
		return nil
	})
	return out, err
}

func kindOf(name string) map[string]any { return map[string]any{"type": name} }

func objectOf(properties map[string]any, required ...string) map[string]any {
	out := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func jsonOf(schema any) map[string]any {
	return map[string]any{"application/json": map[string]any{"schema": schema}}
}

func operation(s service, view *Field) (path, method string, op map[string]any) {
	record := described(view)
	content := objectOf(map[string]any{"content": record}, "content")
	part := objectOf(map[string]any{"content": without(record)}, "content")
	query, write := map[string]any{"query": part}, map[string]any{"write": part}
	both := map[string]any{"query": part, "write": part}
	inPath := func(names ...string) []any {
		out := []any{}
		for _, n := range names {
			out = append(out, map[string]any{"name": n, "in": "path", "required": true, "schema": kindOf("string")})
		}
		return out
	}
	inQuery := func(names ...string) []any {
		out := []any{}
		for _, n := range names {
			kind := "string"
			if n == "page" || n == "pageSize" || n == "depth" {
				kind = "integer"
			}
			out = append(out, map[string]any{"name": n, "in": "query", "schema": kindOf(kind)})
		}
		return out
	}
	answers := func(code int, what string, schema any) map[string]any {
		one := map[string]any{"description": what}
		if schema != nil {
			one["content"] = jsonOf(schema)
		}
		return map[string]any{strconv.Itoa(code): one}
	}
	say := func(summary string, body, params, responses any) map[string]any {
		out := map[string]any{"summary": summary, "responses": responses}
		if body != nil {
			out["requestBody"] = map[string]any{"required": true, "content": jsonOf(body)}
		}
		if params != nil {
			out["parameters"] = params
		}
		return out
	}
	list := objectOf(map[string]any{"count": kindOf("integer"), "next": kindOf("string"), "previous": kindOf("string"), "results": map[string]any{"type": "array", "items": record}}, "count", "results")
	counted := objectOf(map[string]any{"count": kindOf("integer")}, "count")
	switch s.Kind {
	case "list":
		path, method, op = "", "get", say("Find records", nil, inQuery("search", "filter", "orderBy", "ordering", "page", "pageSize", "archived"), answers(200, "A page of records", list))
	case "read":
		path, method, op = "/read", "post", say("Read a record", objectOf(query, "query"), nil, answers(200, "The record", content))
	case "exists":
		path, method, op = "/exists", "post", say("Ask whether there is a record", objectOf(query, "query"), nil,
			answers(200, "Whether there is", objectOf(map[string]any{"answer": objectOf(map[string]any{"status": kindOf("boolean"), "message": kindOf("string")})})))
	case "read-value":
		path, method, op = "/{id}/readValue/{field}.json", "get", say("Read one value", nil, inPath("id", "field"), answers(200, "The value", map[string]any{}))
	case "create":
		path, method, op = "/create", "post", say("Write a new record", objectOf(map[string]any{"write": content}, "write"), nil, answers(200, "The record", content))
	case "create-entries":
		path, method, op = "/createEntries", "post", say("Write new records", objectOf(map[string]any{"write": map[string]any{"type": "array", "items": content, "maxItems": maxEntries}}, "write"), nil,
			answers(201, "Written", objectOf(map[string]any{"count": kindOf("integer"), "records": map[string]any{"type": "array", "items": kindOf("string")}})))
	case "update":
		path, method, op = "/update", "put", say("Change a record", objectOf(both, "query", "write"), nil, answers(200, "The record", content))
	case "update-entries":
		path, method, op = "/updateEntries", "put", say("Change records", objectOf(both, "query", "write"), nil, answers(200, "How many", counted))
	case "update-or-create":
		path, method, op = "/updateOrCreate", "post", say("Change a record, or write it when there is none", objectOf(both, "query", "write"), nil, answers(200, "The record", content))
	case "validate":
		path, method, op = "/validate", "post", say("Check a record without writing it", objectOf(write, "write"), nil,
			answers(200, "What is wrong", objectOf(map[string]any{"valid": kindOf("boolean"), "problems": map[string]any{"type": "array", "items": objectOf(map[string]any{"field": kindOf("string"), "message": kindOf("string")})}})))
	case "delete":
		path, method, op = "/{id}/delete", "delete", say("Delete a record", nil, inPath("id"), answers(204, "Deleted", nil))
	case "delete-entries":
		path, method, op = "/deleteEntries", "post", say("Delete records: those that match, or those whose numbers are given", map[string]any{"oneOf": []any{objectOf(query, "query"),
			objectOf(map[string]any{"records": map[string]any{"type": "array", "items": kindOf("string"), "minItems": 1, "maxItems": maxEntries}}, "records")}}, nil, answers(200, "How many", counted))
	case "archive":
		path, method, op = "/{id}/archive", "post", say("Archive a record", nil, append(inPath("id"), inQuery("undo")...), answers(204, "Archived", nil))
	case "related":
		end := objectOf(map[string]any{"database": kindOf("string"), "field": kindOf("string"), "value": map[string]any{}, "record": kindOf("string")}, "database", "field", "value")
		path, method, op = "/{id}/related", "get", say("The records that one is related to, and how", nil, append(inPath("id"), inQuery("depth", "relation")...),
			answers(200, "Records, and the lines between them", objectOf(map[string]any{
				"records": map[string]any{"type": "array", "items": objectOf(map[string]any{"database": kindOf("string"), "record": kindOf("string"), "distance": kindOf("integer"), "content": kindOf("object")})},
				"lines":   map[string]any{"type": "array", "items": objectOf(map[string]any{"database": kindOf("string"), "record": kindOf("string"), "from": end, "to": end, "content": kindOf("object")})},
				"more":    kindOf("boolean")}, "records", "lines", "more")))
	case "schema":
		path, method, op = "/schema", "get", say("The fields", nil, nil, answers(200, "The schema", kindOf("object")))
	case "export":
		path, method, op = "/export", "get", say("Take the records as a file", nil, inQuery("format", "search", "filter"), answers(200, "CSV, XLSX or JSON", nil))
	case "upload":
		path, method, op = "/files", "post", say("Send a file for a record", objectOf(map[string]any{"name": kindOf("string"), "type": kindOf("string"),
			"content": map[string]any{"type": "string", "contentEncoding": "base64"}}, "name", "type", "content"), nil,
			answers(201, "Its number", objectOf(map[string]any{keyFile: kindOf("integer"), "originalName": kindOf("string"), "type": kindOf("string"), "size": kindOf("integer")})))
	case "download":
		path, method, op = "/files/{file}", "get", say("Get a file", nil, inPath("file"), answers(200, "The file", nil))
	}
	if s.Name != "data-"+s.Kind {
		path, method = "/custom/"+s.Name, "post"
	}
	return path, method, op
}

// without is a schema of which any part will do.
func without(schema map[string]any) map[string]any {
	out := maps.Clone(schema)
	delete(out, "required")
	return out
}

// described is a field in JSON Schema's words only.
func described(f *Field) map[string]any {
	out := map[string]any{"type": f.Type}
	set := func(name string, v any, there bool) {
		if there {
			out[name] = v
		}
	}
	set("title", f.Title, f.Title != "")
	set("description", f.Description, f.Description != "")
	set("examples", []any{f.Example}, f.Example != nil)
	if f.masked {
		out["type"] = "string"
		return out
	}
	if f.Format == formatFile {
		out["type"] = "object"
		out["properties"] = map[string]any{keyFile: kindOf("integer"), "originalName": kindOf("string"), "type": kindOf("string"), "size": kindOf("integer"), "url": kindOf("string")}
		out["required"] = []string{keyFile}
		return out
	}
	if f.Format == formatPoint {
		out["properties"] = map[string]any{"lat": kindOf("number"), "lon": kindOf("number")}
		out["required"] = []string{"lat", "lon"}
		return out
	}
	set("format", f.Format, f.Format != "" && f.Type == "string")
	set("readOnly", true, f.ReadOnly)
	set("enum", f.choices(), len(f.choices()) > 0)
	set("pattern", f.Pattern, f.Pattern != "")
	for name, v := range map[string]*int{"minLength": f.MinLength, "maxLength": f.MaxLength, "minItems": f.MinItems, "maxItems": f.MaxItems} {
		if v != nil {
			out[name] = *v
		}
	}
	for name, v := range map[string]*float64{"minimum": f.Minimum, "maximum": f.Maximum} {
		if v != nil {
			out[name] = *v
		}
	}
	if f.isGroup() {
		properties := map[string]any{}
		for name, one := range f.Properties {
			properties[name] = described(one)
		}
		out["properties"] = properties
		if required := f.required(); len(required) > 0 {
			out["required"] = required
		}
	}
	if f.Type == "array" {
		out["items"] = described(f.Items)
	}
	return out
}
