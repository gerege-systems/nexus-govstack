/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The assistant's skills (skills.go): the built-ins are on from the start, a market
 * skill is on only once installed, and the assistant is handed exactly the
 * ones that are on.
 */

package me_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/me"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

func TestASkillIsTheAssistantsOnceInstalled(t *testing.T) {
	pool := openPool(t)
	_, userID := seedUser(t, pool)
	store := me.New(pool)
	ctx := context.Background()

	r := chi.NewRouter()
	r.Get("/skills", store.HandleSkills)
	r.Post("/skills", store.HandleSkills)
	r.Post("/skills/{id}", store.HandleSkill)
	r.Patch("/skills/{id}", store.HandleSkill)
	r.Delete("/skills/{id}", store.HandleSkill)
	do := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req = req.WithContext(nexus.WithUserScope(nexus.WithUser(ctx, nexus.UserClaims{UserID: userID})))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	has := func(name string) bool {
		for _, k := range store.AssistantSkills(ctx, userID) {
			if k.Name == name {
				return k.Instructions != ""
			}
		}
		return false
	}

	if !has("morning-brief") || has("ux-designer") {
		t.Fatal("from the start the assistant should hold the built-ins and no market skill")
	}
	if code, body := do(http.MethodPost, "/skills/catalog%3Aux-designer", ""); code != http.StatusNoContent {
		t.Fatalf("install: %d %s", code, body)
	}
	if !has("ux-designer") {
		t.Fatal("an installed market skill is not the assistant's")
	}
	_, body := do(http.MethodGet, "/skills", "")
	var list struct {
		Items []me.Skill `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	for _, k := range list.Items {
		if k.Name == "ux-designer" && (!k.Installed || !k.Enabled || k.Installs < 1 || k.Kind != "market") {
			t.Fatalf("the market lists it as %+v", k)
		}
	}

	if code, _ := do(http.MethodPatch, "/skills/catalog:brief", `{"enabled":false}`); code != http.StatusNoContent || has("morning-brief") {
		t.Fatalf("switching a built-in off: %d", code)
	}
	if code, _ := do(http.MethodDelete, "/skills/catalog:brief", ""); code != http.StatusBadRequest {
		t.Fatalf("a built-in was removed: %d", code)
	}
	if code, _ := do(http.MethodDelete, "/skills/catalog:ux-designer", ""); code != http.StatusNoContent || has("ux-designer") {
		t.Fatalf("uninstall: %d", code)
	}

	if code, body := do(http.MethodPost, "/skills", `{"name":"tone","description":"Монгол хэлээр","instructions":"Answer warmly."}`); code != http.StatusCreated {
		t.Fatalf("my own skill: %d %s", code, body)
	}
	if !has("tone") {
		t.Fatal("my own skill is not the assistant's")
	}
	if code, _ := do(http.MethodPost, "/skills/catalog:no-such-skill", ""); code != http.StatusNotFound {
		t.Fatalf("an unknown key: %d", code)
	}
}
