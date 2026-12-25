/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package security

import (
	"io"
	"net/http"
	"sync"

	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
)

// UnfinishedBodiesPerIP is how many requests of one address may be waiting for
// their body at once. A body arrives in milliseconds, so even the people behind
// one carrier NAT, or every client at once behind a proxy TRUSTED_PROXY_CIDRS
// does not name, are far below it.
const UnfinishedBodiesPerIP = 100

// LimitUnfinishedBodies refuses a request with a body when its address already
// has most of them that have not arrived whole. A rate limit does not hold
// those: one that never finishes takes a place in the load shedder until the
// server's read timeout, and a caller inside its budget could fill all of them.
// It belongs before the shedder.
func LimitUnfinishedBodies(most int) func(http.Handler) http.Handler {
	var mu sync.Mutex
	waiting := map[string]int{}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body == nil || r.Body == http.NoBody {
				next.ServeHTTP(w, r)
				return
			}
			ip := RateLimitKey(ClientIP(r))
			mu.Lock()
			if waiting[ip] >= most {
				mu.Unlock()
				// Closed rather than drained: the body is what does not come.
				w.Header().Set("Connection", "close")
				w.Header().Set("Retry-After", "5")
				httpx.Error(w, http.StatusTooManyRequests, "too many unfinished requests from this address")
				return
			}
			waiting[ip]++
			mu.Unlock()
			body := &arriving{ReadCloser: r.Body, done: sync.OnceFunc(func() {
				mu.Lock()
				defer mu.Unlock()
				if waiting[ip]--; waiting[ip] == 0 {
					delete(waiting, ip)
				}
			})}
			defer body.done()
			r.Body = body
			next.ServeHTTP(w, r)
		})
	}
}

// arriving is a body that says when it has been read to its end, or cannot be.
type arriving struct {
	io.ReadCloser
	done func()
}

func (a *arriving) Read(p []byte) (int, error) {
	n, err := a.ReadCloser.Read(p)
	if err != nil {
		a.done()
	}
	return n, err
}
