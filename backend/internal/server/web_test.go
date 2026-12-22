/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheShellIsServedBesideTheAPI(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "assets"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>shell"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "assets", "app-1a2b.js"), []byte("js"), 0o644))
	must(os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("no"), 0o644))
	h := webShell(dir)
	get := func(method, p string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, p, nil))
		return rec
	}
	for _, p := range []string{"/", "/c/123", "/admin"} {
		if rec := get(http.MethodGet, p); rec.Code != 200 || !strings.Contains(rec.Body.String(), "shell") || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: %d %q", p, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
	if rec := get(http.MethodGet, "/assets/app-1a2b.js"); rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("an asset: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	for _, p := range []string{"/api/v1/nothing", "/assets/missing.js", "/../secret.txt", "/oauth2/nothing"} {
		if rec := get(http.MethodGet, p); rec.Code != 404 || rec.Body.String() == "no" {
			t.Errorf("%s answered %d %q", p, rec.Code, rec.Body.String())
		}
	}
	if rec := get(http.MethodPost, "/c/123"); rec.Code != 404 {
		t.Errorf("a POST to the shell answered %d", rec.Code)
	}
}
