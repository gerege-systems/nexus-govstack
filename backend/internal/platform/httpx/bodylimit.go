/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package httpx

import "net/http"

// DefaultMaxBody is the request body every route gets unless it asks for more.
//
// The platform's JSON bodies are a PIN, a form, a pasted paragraph: the
// largest handler-level cap in the core is 64 KiB. A megabyte is generous for
// all of them and still two orders of magnitude below what nginx lets through.
const DefaultMaxBody int64 = 1 << 20

// LimitBody caps every request body before any handler reads it.
//
// Handlers already name their own ceilings (DecodeLimited, MaxBytesReader),
// and they stay the precise answer. This is the floor under the ones that
// forget: a new handler that decodes r.Body directly, url-encoded forms —
// ParseForm reads up to 10 MB by itself — and a module from another repository
// nobody here reviewed. Without it the only process-wide ceiling was nginx's
// 40 MB, paid in memory before the handler's first check, and on the
// pre-authentication routes paid by anyone.
//
// limitFor names the ceiling for one request; a route that legitimately takes
// more (a PDF upload) is raised there, explicitly, rather than every route
// being allowed what the largest one needs. A body that declares itself too
// large is refused with 413 before it is read; one that does not (chunked)
// is cut off at the ceiling, and the handler's read fails with
// *http.MaxBytesError.
func LimitBody(limitFor func(*http.Request) int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := limitFor(r)
			if r.ContentLength > limit {
				// Closed rather than drained: the client has told us how much it
				// is about to send, and reading it to keep the connection is
				// exactly the cost this exists to refuse.
				w.Header().Set("Connection", "close")
				ErrorCode(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "request body is too large")
				return
			}
			if r.Body != nil && r.Body != http.NoBody {
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
