/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package httpx

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// ErrNotUTF8 is what reading a JSON or form body that is not UTF-8 fails with.
var ErrNotUTF8 = errors.New("request body is not valid UTF-8")

// RequireUTF8 refuses text that is not UTF-8 (GovStack govstack-cfr-data#req-1).
//
// encoding/json replaces a bad byte with U+FFFD and carries on, so a body in
// another encoding was stored as question marks with a 200; in a path or a
// query the bytes reached PostgreSQL, whose refusal was a 500. A bad path or
// query is answered 400 here. A bad JSON body fails the handler's own read, the
// way a body over its limit does, and every handler answers that already.
// Uploads (multipart, octet-stream) are bytes, not text, and are left alone.
func RequireUTF8(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query, err := url.QueryUnescape(r.URL.RawQuery)
		if !utf8.ValidString(r.URL.Path) || (err == nil && !utf8.ValidString(query)) {
			ErrorCode(w, http.StatusBadRequest, "INVALID_ENCODING", "the address is not valid UTF-8")
			return
		}
		if r.Body != nil && r.Body != http.NoBody && isJSON(r.Header.Get("Content-Type")) {
			r.Body = &utf8Body{ReadCloser: r.Body}
		}
		next.ServeHTTP(w, r)
	})
}

func isJSON(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	return err == nil && (media == "application/json" || strings.HasSuffix(media, "+json"))
}

// utf8Body checks a body as it is read. A character may be split between two
// reads, so the bytes of an unfinished one are remembered for the next.
type utf8Body struct {
	io.ReadCloser
	partial []byte
	failed  bool
}

func (b *utf8Body) Read(p []byte) (int, error) {
	if b.failed {
		return 0, ErrNotUTF8
	}
	n, err := b.ReadCloser.Read(p)
	pending := p[:n]
	if len(b.partial) > 0 {
		pending = append(b.partial, pending...)
	}
	for len(pending) > 0 {
		char, size := utf8.DecodeRune(pending)
		if char == utf8.RuneError && size == 1 {
			if !utf8.FullRune(pending) && err == nil {
				break
			}
			b.failed = true
			return 0, ErrNotUTF8
		}
		pending = pending[size:]
	}
	b.partial = append([]byte(nil), pending...)
	return n, err
}
