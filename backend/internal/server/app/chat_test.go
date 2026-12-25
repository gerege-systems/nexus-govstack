/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package app

import (
	"reflect"
	"testing"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/ai"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/chat"
)

// The assistant is told which tools the earlier answers used: what it may do
// unasked depends on it.
func TestTheAssistantIsToldTheToolsOfEarlierAnswers(t *testing.T) {
	got := historyOf([]chat.Turn{{Role: "user", Text: "Find my mail"}, {Role: "assistant", Text: "Found", Tools: []string{"c_mail__search"}}})
	want := []ai.ChatMessage{{Role: "user", Text: "Find my mail"}, {Role: "model", Text: "Found", Tools: []string{"c_mail__search"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the assistant was sent %+v, want %+v", got, want)
	}
}
