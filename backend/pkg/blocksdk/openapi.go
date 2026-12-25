/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
)

// The routes every block has.
//
//go:embed openapi.json
var ownOpenAPI []byte

// mergeOpenAPI adds the SDK's paths and components to the block's document. A
// name in both is a mistake: one of them would describe the wrong thing.
func mergeOpenAPI(raw []byte) ([]byte, error) {
	var doc, own map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("blocksdk: the OpenAPI document: %w", err)
	}
	if err := json.Unmarshal(ownOpenAPI, &own); err != nil {
		return nil, fmt.Errorf("blocksdk: the SDK's OpenAPI document: %w", err)
	}
	if doc["openapi"] == nil || doc["info"] == nil {
		return nil, errors.New("blocksdk: the OpenAPI document needs openapi and info")
	}
	if err := mergeInto(doc, own, ""); err != nil {
		return nil, err
	}
	return json.MarshalIndent(doc, "", "  ")
}

func mergeInto(dst, src map[string]any, at string) error {
	for name, value := range src {
		have, taken := dst[name]
		if !taken {
			dst[name] = value
			continue
		}
		a, okA := have.(map[string]any)
		b, okB := value.(map[string]any)
		// paths, components and the kinds of component are shared; what is
		// inside them is not.
		if !okA || !okB || strings.Count(at, "/") >= 2 || strings.HasPrefix(at, "/paths") {
			return fmt.Errorf("blocksdk: the OpenAPI document has %s/%s, which is the SDK's", at, name)
		}
		if err := mergeInto(a, b, at+"/"+name); err != nil {
			return err
		}
	}
	return nil
}

// undocumented are routes for a person's browser and for monitoring.
var undocumented = []string{"GET /", "GET /web/*", "GET /look/{file}", "GET /config.json"}

// CheckOpenAPI says which routes the document leaves out, and which of its
// operations have no route. A block's test calls it, so that the two cannot
// drift apart.
func (b *Block) CheckOpenAPI() error {
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(b.openapi, &doc); err != nil {
		return err
	}
	documented := map[string]bool{}
	for path, operations := range doc.Paths {
		if !b.HasAdmins() && strings.HasPrefix(path, "/admin/") {
			continue
		}
		for method := range operations {
			if method != "parameters" {
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}
	var whole map[string]any
	if err := json.Unmarshal(b.openapi, &whole); err != nil {
		return err
	}
	wrong := danglingRefs(whole, whole)
	if err := chi.Walk(b.Router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		name := method + " " + route
		if !documented[name] && route != "/metrics" && !slices.Contains(undocumented, name) {
			wrong = append(wrong, name+" is not in the document")
		}
		delete(documented, name)
		return nil
	}); err != nil {
		return err
	}
	for name := range documented {
		wrong = append(wrong, name+" is in the document and has no route")
	}
	if len(wrong) == 0 {
		return nil
	}
	slices.Sort(wrong)
	wrong = slices.Compact(wrong)
	return errors.New(strings.Join(wrong, "\n"))
}

// danglingRefs lists the references inside the document that lead nowhere. A
// property that is itself called $ref (SCIM has one) is not a reference: its
// value is a schema, not a string.
func danglingRefs(doc map[string]any, at any) []string {
	var wrong []string
	switch v := at.(type) {
	case []any:
		for _, item := range v {
			wrong = append(wrong, danglingRefs(doc, item)...)
		}
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, "#/") {
			var to any = doc
			for _, part := range strings.Split(ref[2:], "/") {
				within, _ := to.(map[string]any)
				to = within[strings.NewReplacer("~1", "/", "~0", "~").Replace(part)]
			}
			if to == nil {
				wrong = append(wrong, ref+" is referred to and is not in the document")
			}
		}
		for _, item := range v {
			wrong = append(wrong, danglingRefs(doc, item)...)
		}
	}
	return wrong
}
