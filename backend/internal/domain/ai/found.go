/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/textcut"
)

// found is a tool's result kept from the model by the data policy.
type found struct {
	tool   string
	result map[string]any
}

// renderFound is the answer the person reads when the model may not: what
// each tool found, as markdown, written here rather than by the model.
func renderFound(shown []found, lang string) string {
	mn := lang != "en"
	var b strings.Builder
	for _, f := range shown {
		if b.Len() > 0 {
			b.WriteString("\n\n---\n\n")
		}
		if msg, ok := f.result["error"]; ok {
			fmt.Fprintf(&b, "_%s: %v_", f.tool, msg)
			continue
		}
		if items, ok := asItems(f.result["items"]); ok {
			if len(items) == 0 {
				b.WriteString(pick(mn, "Юу ч олдсонгүй.", "Nothing found."))
			}
			for i, item := range items {
				if i > 0 {
					b.WriteString("\n\n")
				}
				fmt.Fprintf(&b, "**%v**\n\n%v", item["title"], item["content"])
				if url, _ := item["source_url"].(string); url != "" {
					fmt.Fprintf(&b, "\n\n[%s](%s)", pick(mn, "Эх сурвалж", "Source"), url)
				}
			}
			continue
		}
		raw, _ := json.MarshalIndent(f.result, "", "  ")
		fmt.Fprintf(&b, "**%s**\n\n```json\n%s\n```", f.tool, textcut.Runes(string(raw), 8000))
	}
	return b.String()
}

// asItems reads a list of titled entries (search_knowledge's shape), typed or
// decoded.
func asItems(v any) ([]map[string]any, bool) {
	switch v := v.(type) {
	case []map[string]any:
		return v, true
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, e := range v {
			m, ok := e.(map[string]any)
			if !ok || m["title"] == nil {
				return nil, false
			}
			out = append(out, m)
		}
		return out, true
	}
	return nil, false
}

func pick(mn bool, m, e string) string {
	if mn {
		return m
	}
	return e
}
