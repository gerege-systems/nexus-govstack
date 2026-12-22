/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package chat_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/chat"
)

// A member's prompts are their own in one workspace: kept, listed by name,
// changed and deleted by them alone, and bounded.
func TestPromptsAreTheMembersOwn(t *testing.T) {
	f := newFixture(t)
	made := decode[chat.Prompt](t, f.do(t, f.workspace, f.author, http.MethodPost, "/me/prompts", `{"name":" Тайлан ","body":"7 хоногийн тайланг товчил"}`), http.StatusCreated)
	if made.Name != "Тайлан" || made.ID == "" {
		t.Fatalf("made %+v", made)
	}
	decode[chat.Prompt](t, f.do(t, f.workspace, f.author, http.MethodPost, "/me/prompts", `{"name":"Орчуулга","body":"Англи руу орчуул"}`), http.StatusCreated)
	for _, bad := range []string{`{"name":"","body":"x"}`, `{"name":"x","body":"  "}`, `{"name":"` + strings.Repeat("я", chat.MaxPromptName+1) + `","body":"x"}`} {
		if rec := f.do(t, f.workspace, f.author, http.MethodPost, "/me/prompts", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s answered %d", bad, rec.Code)
		}
	}

	list := decode[struct{ Prompts []chat.Prompt }](t, f.do(t, f.workspace, f.author, http.MethodGet, "/me/prompts", ""), http.StatusOK)
	if len(list.Prompts) != 2 || list.Prompts[0].Name != "Орчуулга" || list.Prompts[1].Name != "Тайлан" {
		t.Fatalf("listed %+v", list.Prompts)
	}
	// Nobody else sees or touches them: not a colleague, not the author elsewhere.
	for _, who := range [][2]string{{f.workspace, f.colleague}, {f.other, f.author}} {
		if got := decode[struct{ Prompts []chat.Prompt }](t, f.do(t, who[0], who[1], http.MethodGet, "/me/prompts", ""), http.StatusOK); len(got.Prompts) != 0 {
			t.Errorf("%v sees %+v", who, got.Prompts)
		}
		if rec := f.do(t, who[0], who[1], http.MethodPut, "/me/prompts/"+made.ID, `{"name":"x","body":"y"}`); rec.Code != http.StatusNotFound {
			t.Errorf("%v changed it: %d", who, rec.Code)
		}
		if rec := f.do(t, who[0], who[1], http.MethodDelete, "/me/prompts/"+made.ID, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%v deleted it: %d", who, rec.Code)
		}
	}

	changed := decode[chat.Prompt](t, f.do(t, f.workspace, f.author, http.MethodPut, "/me/prompts/"+made.ID, `{"name":"Тайлан","body":"Сарын тайланг товчил"}`), http.StatusOK)
	if changed.Body != "Сарын тайланг товчил" {
		t.Errorf("changed %+v", changed)
	}
	if rec := f.do(t, f.workspace, f.author, http.MethodDelete, "/me/prompts/"+made.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete answered %d", rec.Code)
	}
	if rec := f.do(t, f.workspace, f.author, http.MethodDelete, "/me/prompts/"+made.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("a second delete answered %d", rec.Code)
	}
}
