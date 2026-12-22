/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * docs/openapi.json, written from the router.
 *
 * GovStack asks for an OpenAPI 3 definition of every external endpoint
 * (govstack-cfr-quality#req-4). One written by hand describes the API its author
 * remembers; this one is rendered from the route table, so it lists every
 * endpoint that exists and none that does not. What it does not have yet is the
 * shape of each body: those come with each building block's own API.
 *
 *	go test ./internal/server -run TestTheOpenAPIDocument -update
 */

package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/host/hosttest"
)

type object = map[string]any

var pathParameter = regexp.MustCompile(`\{([A-Za-z_]+)\}`)

func TestTheOpenAPIDocumentIsTheRouter(t *testing.T) {
	routes, err := hosttest.Routes(routerUnderTest(t))
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(openAPI(routes), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')

	golden := filepath.Join("..", "..", "..", "docs", "openapi.json")
	if *updateRoutes {
		if err := os.WriteFile(golden, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden) // #nosec G304 -- a fixed path in the repository
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("docs/openapi.json is not the router's; run: go test ./internal/server -run TestTheOpenAPIDocument -update")
	}
}

func openAPI(routes []hosttest.Route) object {
	paths := object{}
	for _, route := range routes {
		// A mount admitting a whole subtree is an app's own API, which its own
		// document describes.
		if strings.HasSuffix(route.Pattern, "*") {
			continue
		}
		method := strings.ToLower(route.Method)
		if method == "any" {
			method = "get"
		}
		path := strings.TrimSuffix(route.Pattern, "/")
		operations, ok := paths[path].(object)
		if !ok {
			operations = object{}
			paths[path] = operations
		}
		operations[method] = operation(method, path, isPublic(route.Pattern))
	}
	return object{
		"openapi": "3.0.3",
		"info": object{
			"title":       "Gerege Nexus API",
			"version":     "1",
			"description": "Generated from the server's route table. Bodies are JSON in UTF-8; timestamps are ISO 8601 in UTC.",
			"license":     object{"name": "Apache-2.0", "url": "https://www.apache.org/licenses/LICENSE-2.0"},
		},
		"servers": []object{{"url": "/"}},
		"paths":   paths,
		"components": object{
			"securitySchemes": object{
				"session": object{"type": "apiKey", "in": "cookie", "name": "__Host-session_token",
					"description": "The session cookie; session_token outside production. A write also needs an Origin or Sec-Fetch-Site of this site."},
			},
			"schemas": object{
				"Error": object{
					"type": "object", "required": []string{"error"},
					"properties": object{
						"error": object{"type": "string", "description": "What went wrong, for a person."},
						"code":  object{"type": "string", "description": "A stable reason a program can branch on, when there is one."},
					},
				},
			},
		},
	}
}

func operation(method, path string, public bool) object {
	failure := object{
		"description": "Refused or failed.",
		"content":     object{"application/json": object{"schema": object{"$ref": "#/components/schemas/Error"}}},
	}
	op := object{
		"operationId": operationID(method, path),
		"tags":        []string{tag(path)},
		"responses":   object{"2XX": object{"description": "Done."}, "4XX": failure, "5XX": failure},
	}
	if public {
		op["security"] = []object{}
	} else {
		op["security"] = []object{{"session": []string{}}}
	}
	var parameters []object
	for _, match := range pathParameter.FindAllStringSubmatch(path, -1) {
		parameters = append(parameters, object{
			"name": match[1], "in": "path", "required": true, "schema": object{"type": "string"},
		})
	}
	if parameters != nil {
		op["parameters"] = parameters
	}
	return op
}

// operationID is the method and the path in one word: getMeSessions.
func operationID(method, path string) string {
	var id strings.Builder
	id.WriteString(method)
	path = strings.TrimPrefix(path, "/api/v1")
	for _, word := range strings.FieldsFunc(path, func(r rune) bool { return strings.ContainsRune("/-_.{}", r) }) {
		id.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}
	return id.String()
}

// tag is the collection a path belongs to: "me", "workspace", "oauth2".
func tag(path string) string {
	path = strings.TrimPrefix(strings.TrimPrefix(path, "/api/v1"), "/")
	first, _, _ := strings.Cut(path, "/")
	return strings.TrimPrefix(first, ".")
}
