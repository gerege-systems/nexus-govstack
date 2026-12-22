/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package knowledge

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/credentials"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/settings"
)

// maxChunk bounds one passage, in runes: enough for a section, small enough that
// four of them fit a model's turn beside the conversation.
const maxChunk = 1800

var htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)

// Build reads the platform's knowledge from a checkout rooted at root: the docs, the
// README, the API route table and the settings and credentials as the code
// registers them (descriptions only, never values). Not the changelog: every release
// edits it, and a pack that went stale with each release commit would fail them all.
func Build(root string) ([]Chunk, error) {
	var docs []string
	for _, pattern := range []string{"README*.md", "docs/*.md", "docs/systems/*.md", "docs/native/*.md"} {
		found, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		docs = append(docs, found...)
	}
	slices.Sort(docs)
	var out []Chunk
	for _, path := range docs {
		raw, err := os.ReadFile(path) // #nosec G304 -- the checkout's own docs
		if err != nil {
			return nil, err
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, markdown(filepath.ToSlash(rel), string(raw))...)
	}
	table, err := os.ReadFile(filepath.Join(root, "backend/internal/server/testdata/routes.txt")) // #nosec G304 -- a fixed file of the checkout
	if err == nil {
		out = append(out, routes(string(table))...)
	}
	out = append(out, registries()...)
	return out, nil
}

// markdown splits a document at its headings into passages titled "Document › Section".
func markdown(source, text string) []Chunk {
	text = htmlComment.ReplaceAllString(text, "")
	doc := strings.TrimSuffix(filepath.Base(source), ".md")
	var out []Chunk
	section, body := "", []string{}
	flush := func() {
		content := strings.TrimSpace(strings.Join(body, "\n"))
		if content == "" {
			return
		}
		title := doc
		if section != "" && section != doc {
			title = doc + " › " + section
		}
		for _, part := range split(content) {
			out = append(out, Chunk{Title: title, Content: part, Source: source})
		}
	}
	inCode := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inCode = !inCode
		}
		if !inCode && strings.HasPrefix(line, "#") {
			heading := strings.TrimSpace(strings.TrimLeft(line, "#"))
			if strings.HasPrefix(line, "# ") && section == "" && len(out) == 0 && len(body) == 0 {
				doc = heading
				continue
			}
			flush()
			section, body = heading, nil
			continue
		}
		body = append(body, line)
	}
	flush()
	return out
}

// split cuts a long passage at paragraph breaks into pieces of at most maxChunk runes.
func split(text string) []string {
	if utf8.RuneCountInString(text) <= maxChunk {
		return []string{text}
	}
	var out []string
	var cur strings.Builder
	for _, para := range strings.Split(text, "\n\n") {
		if cur.Len() > 0 && utf8.RuneCountInString(cur.String())+utf8.RuneCountInString(para) > maxChunk {
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		}
		for utf8.RuneCountInString(para) > maxChunk {
			r := []rune(para)
			out = append(out, string(r[:maxChunk]))
			para = string(r[maxChunk:])
		}
		cur.WriteString(para + "\n\n")
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// routes groups the API route table by its first path segments: what the platform answers.
func routes(table string) []Chunk {
	groups := map[string][]string{}
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(table), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		parts := strings.SplitN(strings.TrimPrefix(fields[1], "/"), "/", 4)
		key := "/" + strings.Join(parts[:min(len(parts), 3)], "/")
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], line)
	}
	var out []Chunk
	for _, key := range order {
		for _, part := range split(strings.Join(groups[key], "\n\n")) {
			out = append(out, Chunk{Title: "API маршрут › " + key, Content: strings.ReplaceAll(part, "\n\n", "\n"),
				Source: "backend/internal/server/testdata/routes.txt"})
		}
	}
	return out
}

// registries are the deployment's settings and credentials (/admin) as the code declares them.
func registries() []Chunk {
	var lines []string
	for _, s := range settings.All() {
		line := fmt.Sprintf("- %s (%s, анхдагч %q", s.Key, s.Kind, s.Default)
		if s.Env != "" {
			line += ", env " + s.Env
		}
		if len(s.Options) > 0 {
			line += ", сонголт: " + strings.Join(s.Options, ", ")
		}
		lines = append(lines, line+"): "+s.Description)
	}
	out := grouped("Платформын тохиргоо (/admin)", "backend/internal/platform/settings", lines)
	lines = nil
	for _, c := range credentials.All() {
		lines = append(lines, fmt.Sprintf("- %s (env %s): %s", c.Name, c.Env, c.Description))
	}
	return append(out, grouped("Платформын нууц түлхүүрүүд (credentials, /admin)", "backend/internal/platform/credentials", lines)...)
}

func grouped(title, source string, lines []string) []Chunk {
	slices.Sort(lines)
	var out []Chunk
	for _, part := range split(strings.Join(lines, "\n\n")) {
		out = append(out, Chunk{Title: title, Content: part, Source: source})
	}
	return out
}
