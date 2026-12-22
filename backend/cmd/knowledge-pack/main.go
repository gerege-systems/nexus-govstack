/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Command knowledge-pack rebuilds the assistant's knowledge of the platform from the
// checkout (internal/domain/ai/knowledge/pack.json). Run from backend/ after the docs,
// the routes or the settings and credentials change:
//
//	go run ./cmd/knowledge-pack
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/ai/knowledge"
)

func main() {
	chunks, err := knowledge.Build("..")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	raw, err := json.MarshalIndent(chunks, "", " ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile("internal/domain/ai/knowledge/pack.json", append(raw, '\n'), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("%d passages\n", len(chunks))
}
