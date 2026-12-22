/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package httpx_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

func TestOnlyUTF8TextIsAccepted(t *testing.T) {
	handler := httpx.RequireUTF8(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if r.Header.Get("Content-Type") != "application/json" {
			_, _ = io.Copy(io.Discard, r.Body)
			return
		}
		if err := httpx.DecodeLimited(r, &body, 1<<10); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.Name != "Өлзий" {
			t.Errorf("the body was changed on the way: %q", body.Name)
		}
	}))
	cases := map[string]struct {
		target, contentType, body string
		want                      int
	}{
		"Mongolian text":     {"/a?q=%D3%A8", "application/json", `{"name":"Өлзий"}`, 200},
		"Latin-1 body":       {"/a", "application/json", "{\"name\":\"\xd6lzii\"}", 400},
		"body cut mid-rune":  {"/a", "application/json", "{\"name\":\"\xd3", 400},
		"Latin-1 query":      {"/a?q=%D6", "", "", 400},
		"Latin-1 path":       {"/%D6", "", "", 400},
		"an upload is bytes": {"/a", "application/octet-stream", "\xff\xfe", 200},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// One byte at a time, so that every character is split between reads.
			req := httptest.NewRequest(http.MethodPost, tc.target, iotest.OneByteReader(strings.NewReader(tc.body)))
			req.Header.Set("Content-Type", tc.contentType)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("answered %d, want %d", rec.Code, tc.want)
			}
		})
	}
}
