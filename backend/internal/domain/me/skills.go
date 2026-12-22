/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// Skills are what the assistant can be taught: a name, when it fits
// (description) and how to go about it (instructions). The assistant sees the
// names and descriptions of a person's skills that are on and loads a skill's
// instructions when a task calls for it (ai.UseSkills, the use_skill tool), or
// the person names one with «/» in the composer.
//
// Three kinds: built-in (skillCatalog, Builtin — everyone's, can be switched
// off), the market (skillCatalog — installed one by one) and a person's own.
// A catalogue skill the person touched is a person_skills row keyed by its key
// in `builtin`; a person's own has none.

// Skill is one skill as the person sees it.
type Skill struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"` // builtin | market | mine
	Category     string `json:"category,omitempty"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Instructions string `json:"instructions"`
	Installed    bool   `json:"installed"`
	Enabled      bool   `json:"enabled"`
	Installs     int    `json:"installs"`
}

const catalogPrefix = "catalog:"

func catalogSkill(key string) (SkillDef, bool) {
	for _, d := range skillCatalog {
		if d.Key == key {
			return d, true
		}
	}
	return SkillDef{}, false
}

// skills is the whole catalogue as this person has it, then their own.
func (s *Store) skills(ctx context.Context, userID, lang string) ([]Skill, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id::text, coalesce(builtin, ''), name, description, instructions, enabled FROM registry.user_skills
		  WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	touched := map[string]bool{} // catalogue key → enabled
	mine := []Skill{}
	for rows.Next() {
		var k Skill
		var key string
		if err := rows.Scan(&k.ID, &key, &k.Name, &k.Description, &k.Instructions, &k.Enabled); err != nil {
			return nil, err
		}
		if key != "" {
			touched[key] = k.Enabled
			continue
		}
		k.Kind, k.Installed = "mine", true
		mine = append(mine, k)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// How many people have each market skill on: the market's popularity.
	installs := map[string]int{}
	counted, err := s.db.Query(ctx,
		`SELECT builtin, count(*) FROM registry.user_skills WHERE builtin IS NOT NULL AND enabled GROUP BY builtin`)
	if err != nil {
		return nil, err
	}
	defer counted.Close()
	for counted.Next() {
		var key string
		var n int
		if err := counted.Scan(&key, &n); err != nil {
			return nil, err
		}
		installs[key] = n
	}
	if err := counted.Err(); err != nil {
		return nil, err
	}

	out := make([]Skill, 0, len(skillCatalog)+len(mine))
	for _, d := range skillCatalog {
		k := Skill{ID: catalogPrefix + d.Key, Kind: "market", Category: d.Category, Name: d.Name,
			Description: d.Description, Instructions: d.Instructions, Installs: installs[d.Key]}
		if lang == "en" {
			k.Description = d.DescriptionEn
		}
		enabled, seen := touched[d.Key]
		if d.Builtin {
			k.Kind, k.Installed, k.Enabled = "builtin", true, !seen || enabled
		} else {
			k.Installed, k.Enabled = seen, seen && enabled
		}
		out = append(out, k)
	}
	return append(out, mine...), nil
}

// SkillCard is a skill as the assistant takes it (ai.SkillCard; the server
// converts, so this package need not import ai).
type SkillCard struct {
	Name         string
	Description  string
	Instructions string
}

// AssistantSkills are the skills the assistant may use for this person: the
// ones that are on (ai.UseSkills).
func (s *Store) AssistantSkills(ctx context.Context, userID string) []SkillCard {
	list, err := s.skills(ctx, userID, "en")
	if err != nil {
		return nil
	}
	cards := []SkillCard{}
	for _, k := range list {
		if k.Enabled {
			cards = append(cards, SkillCard{Name: k.Name, Description: k.Description, Instructions: k.Instructions})
		}
	}
	return cards
}

func validSkill(name, description, instructions string) error {
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 100 {
		return invalid("a skill needs a name of at most 100 characters")
	}
	if utf8.RuneCountInString(description) > 500 {
		return invalid("a skill's description is at most 500 characters")
	}
	if strings.TrimSpace(instructions) == "" || utf8.RuneCountInString(instructions) > 20000 {
		return invalid("a skill needs instructions of at most 20 000 characters")
	}
	return nil
}

// HandleSkills lists every skill (GET) or adds the person's own (POST {name,
// description, instructions}).
func (s *Store) HandleSkills(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost {
		var req struct {
			Name         string `json:"name"`
			Description  string `json:"description"`
			Instructions string `json:"instructions"`
		}
		if httpx.DecodeLimited(r, &req, 64<<10) != nil {
			httpx.Error(w, http.StatusBadRequest, "invalid skill")
			return
		}
		if err := validSkill(req.Name, req.Description, req.Instructions); err != nil {
			workFailure(w, r, err, "keep the skill")
			return
		}
		k := Skill{Kind: "mine", Name: strings.TrimSpace(req.Name), Description: strings.TrimSpace(req.Description),
			Instructions: strings.TrimSpace(req.Instructions), Installed: true, Enabled: true}
		if err := s.db.QueryRow(r.Context(),
			`INSERT INTO registry.user_skills (user_id, name, description, instructions) VALUES ($1, $2, $3, $4) RETURNING id::text`,
			userID, k.Name, k.Description, k.Instructions).Scan(&k.ID); err != nil {
			workFailure(w, r, err, "keep the skill")
			return
		}
		httpx.JSON(w, http.StatusCreated, k)
		return
	}
	list, err := s.skills(r.Context(), userID, r.URL.Query().Get("lang"))
	if err != nil {
		workFailure(w, r, err, "read the skills")
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": list})
}

// HandleSkill acts on one skill. A catalogue skill (catalog:<key>) is
// installed (POST), switched on or off (PATCH {enabled}) or uninstalled
// (DELETE; a built-in cannot be). A person's own is edited (PATCH) or deleted.
func (s *Store) HandleSkill(w http.ResponseWriter, r *http.Request) {
	userID, ok := notifyCaller(w, r)
	if !ok {
		return
	}
	// A client escapes the colon of catalog:<key> (encodeURIComponent), and chi
	// hands the parameter over as it came.
	id, err := url.PathUnescape(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	if key, found := strings.CutPrefix(id, catalogPrefix); found {
		s.catalogSkillAction(w, r, userID, key)
		return
	}
	if uuid.Validate(id) != nil || r.Method == http.MethodPost {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method == http.MethodDelete {
		if _, err := s.db.Exec(r.Context(), `DELETE FROM registry.user_skills WHERE user_id = $1 AND id = $2 AND builtin IS NULL`, userID, id); err != nil {
			workFailure(w, r, err, "delete the skill")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req struct {
		Name         *string `json:"name"`
		Description  *string `json:"description"`
		Instructions *string `json:"instructions"`
		Enabled      *bool   `json:"enabled"`
	}
	if httpx.DecodeLimited(r, &req, 64<<10) != nil {
		httpx.Error(w, http.StatusBadRequest, "invalid skill")
		return
	}
	if (req.Name != nil && (strings.TrimSpace(*req.Name) == "" || utf8.RuneCountInString(*req.Name) > 100)) ||
		(req.Description != nil && utf8.RuneCountInString(*req.Description) > 500) ||
		(req.Instructions != nil && (strings.TrimSpace(*req.Instructions) == "" || utf8.RuneCountInString(*req.Instructions) > 20000)) {
		workFailure(w, r, invalid("a skill needs a name (100), a description (500) and instructions (20 000) within their lengths"), "keep the skill")
		return
	}
	k := Skill{Kind: "mine", Installed: true}
	err = s.db.QueryRow(r.Context(),
		`UPDATE registry.user_skills
		    SET name = coalesce($3, name), description = coalesce($4, description),
		        instructions = coalesce($5, instructions), enabled = coalesce($6, enabled)
		  WHERE user_id = $1 AND id = $2 AND builtin IS NULL
		  RETURNING id::text, name, description, instructions, enabled`,
		userID, id, req.Name, req.Description, req.Instructions, req.Enabled).
		Scan(&k.ID, &k.Name, &k.Description, &k.Instructions, &k.Enabled)
	if err != nil {
		workFailure(w, r, err, "keep the skill")
		return
	}
	httpx.JSON(w, http.StatusOK, k)
}

func (s *Store) catalogSkillAction(w http.ResponseWriter, r *http.Request, userID, key string) {
	d, known := catalogSkill(key)
	if !known {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	enabled := true
	switch r.Method {
	case http.MethodPost: // install
	case http.MethodPatch:
		var req struct {
			Enabled *bool `json:"enabled"`
		}
		if httpx.DecodeLimited(r, &req, 4<<10) != nil || req.Enabled == nil {
			httpx.Error(w, http.StatusBadRequest, "a catalogue skill can only be switched on or off")
			return
		}
		enabled = *req.Enabled
	case http.MethodDelete:
		if d.Builtin {
			httpx.Error(w, http.StatusBadRequest, "a built-in skill can be switched off, not removed")
			return
		}
		if _, err := s.db.Exec(r.Context(), `DELETE FROM registry.user_skills WHERE user_id = $1 AND builtin = $2`, userID, key); err != nil {
			workFailure(w, r, err, "remove the skill")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO registry.user_skills (user_id, builtin, name, enabled) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (user_id, builtin) DO UPDATE SET enabled = excluded.enabled`, userID, key, d.Name, enabled); err != nil {
		workFailure(w, r, err, "keep the skill")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
