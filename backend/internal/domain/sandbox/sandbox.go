/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

// Package sandbox lets a person who is signed in take a trial key of a building
// block, for its sandbox: a copy of the block with nobody's real data. The
// block makes the key, keeps its digest and ends it (blocksdk, issue.go); the
// platform says for whom, and is the only one the block listens to.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// The sandbox of this deployment. Without all three there is none, and the
// developer page does not mention it.
const (
	// EnvURL is where developers call the blocks: EnvURL/<block>.
	EnvURL = "SANDBOX_URL"
	// EnvBlocks says where the platform reaches them: messaging=http://host:8080,…
	EnvBlocks = "SANDBOX_BLOCKS"
	// EnvKey is what the blocks know the platform by (BLOCK_ISSUER_KEY there).
	EnvKey = "SANDBOX_ISSUER_KEY"
)

type block struct{ id, address string }

// Handlers is the developer page's surface over the sandbox.
type Handlers struct {
	url, key string
	blocks   []block
	http     *http.Client
}

// FromEnv reads the sandbox's settings.
func FromEnv() (*Handlers, error) {
	h := &Handlers{url: strings.TrimRight(os.Getenv(EnvURL), "/"), key: os.Getenv(EnvKey), http: &http.Client{Timeout: 5 * time.Second,
		// A block answers itself. Following would carry the key elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for _, part := range strings.Split(os.Getenv(EnvBlocks), ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		id, address, _ := strings.Cut(part, "=")
		if u, err := url.Parse(address); id == "" || err != nil || u.Host == "" {
			return nil, fmt.Errorf("sandbox: %s must be block=http://host:port, separated by commas", EnvBlocks)
		}
		h.blocks = append(h.blocks, block{id, strings.TrimRight(address, "/")})
	}
	if set := len(h.blocks) > 0; set != (h.url != "") || set != (h.key != "") {
		return nil, fmt.Errorf("sandbox: %s, %s and %s go together", EnvURL, EnvBlocks, EnvKey)
	}
	return h, nil
}

// Routes mounts /sandbox-keys inside the authenticated group. Everybody who is
// signed in may take keys, and sees and revokes only their own.
func (h *Handlers) Routes(r chi.Router) {
	r.Get("/sandbox-keys", h.list)
	r.Post("/sandbox-keys", h.issue)
	r.Delete("/sandbox-keys/{block}/{id}", h.revoke)
}

type key struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Permissions []string  `json:"permissions"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	Key         string    `json:"key,omitempty"`
}

type offered struct {
	ID        string `json:"id"`
	Available bool   `json:"available"`
	Keys      []key  `json:"keys"`
}

func owner(w http.ResponseWriter, r *http.Request) (string, bool) {
	claims, err := nexus.UserFromContext(r.Context())
	if err != nil || claims.UserID == "" {
		nexus.Error(w, http.StatusUnauthorized, "sign in again")
		return "", false
	}
	return claims.UserID, true
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	who, ok := owner(w, r)
	if !ok {
		return
	}
	all := make([]offered, len(h.blocks))
	var wait sync.WaitGroup
	for i, b := range h.blocks {
		wait.Go(func() {
			var answer struct {
				Keys []key `json:"keys"`
			}
			status, err := h.ask(r.Context(), http.MethodGet, b, "", who, nil, &answer)
			if err != nil || status != http.StatusOK {
				slog.WarnContext(r.Context(), "a sandbox block does not answer", "block", b.id, "status", status, "error", err)
			}
			all[i] = offered{ID: b.id, Available: err == nil && status == http.StatusOK, Keys: append([]key{}, answer.Keys...)}
		})
	}
	wait.Wait()
	nexus.JSON(w, http.StatusOK, map[string]any{"url": h.url, "blocks": all})
}

func (h *Handlers) issue(w http.ResponseWriter, r *http.Request) {
	who, ok := owner(w, r)
	if !ok {
		return
	}
	var body struct {
		Block string `json:"block"`
		Name  string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		nexus.Error(w, http.StatusBadRequest, "invalid payload")
		return
	}
	b, ok := h.find(w, body.Block)
	if !ok {
		return
	}
	var made key
	status, err := h.ask(r.Context(), http.MethodPost, b, "", who, map[string]string{"name": body.Name}, &made)
	switch {
	case err == nil && status == http.StatusCreated && made.Key != "":
		w.Header().Set("Cache-Control", "no-store")
		nexus.JSON(w, http.StatusCreated, made)
	case err == nil && status == http.StatusBadRequest:
		nexus.Error(w, http.StatusBadRequest, "a key needs a name of at most 200 characters")
	case err == nil && status == http.StatusConflict:
		nexus.Error(w, http.StatusConflict, "you have as many keys of this block as there may be; revoke one first")
	default:
		h.broken(w, r, b, status, err)
	}
}

func (h *Handlers) revoke(w http.ResponseWriter, r *http.Request) {
	who, ok := owner(w, r)
	if !ok {
		return
	}
	b, ok := h.find(w, chi.URLParam(r, "block"))
	if !ok {
		return
	}
	status, err := h.ask(r.Context(), http.MethodDelete, b, "/"+url.PathEscape(chi.URLParam(r, "id")), who, nil, nil)
	switch {
	case err == nil && status == http.StatusNoContent:
		w.WriteHeader(http.StatusNoContent)
	case err == nil && status == http.StatusNotFound:
		nexus.Error(w, http.StatusNotFound, "no such key in use")
	default:
		h.broken(w, r, b, status, err)
	}
}

func (h *Handlers) find(w http.ResponseWriter, id string) (block, bool) {
	for _, b := range h.blocks {
		if b.id == id {
			return b, true
		}
	}
	nexus.Error(w, http.StatusNotFound, "the sandbox has no such block")
	return block{}, false
}

func (h *Handlers) broken(w http.ResponseWriter, r *http.Request, b block, status int, err error) {
	slog.ErrorContext(r.Context(), "the sandbox refused the platform", "block", b.id, "status", status, "error", err)
	nexus.Error(w, http.StatusBadGateway, "the sandbox does not answer; try again shortly")
}

// ask calls a block for a person. into is filled from a successful answer.
func (h *Handlers) ask(ctx context.Context, method string, b block, path, who string, body, into any) (int, error) {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.address+"/issued-keys"+path+"?owner="+url.QueryEscape(who), payload)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+h.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := h.http.Do(req) // #nosec G704 -- the address is the operator's, the path is escaped
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	if into != nil && res.StatusCode < 300 {
		return res.StatusCode, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(into)
	}
	return res.StatusCode, nil
}
