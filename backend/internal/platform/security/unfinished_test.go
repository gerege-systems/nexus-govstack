/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package security

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOnlyBodiesThatDoNotArriveCount(t *testing.T) {
	const most = 2
	ask := func(h http.Handler, address string, body io.Reader) int {
		r := httptest.NewRequest(http.MethodPost, "/", body)
		r.RemoteAddr = address + ":1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}

	// Each request asks once more from inside itself, so that it is still being
	// served when the next one comes.
	nested := func(times int, read bool, last string) int {
		var h http.Handler
		h = LimitUnfinishedBodies(most)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if read {
				_, _ = io.Copy(io.Discard, r.Body)
			}
			switch times--; {
			case times > 0:
				w.WriteHeader(ask(h, "203.0.113.1", strings.NewReader("{}")))
			case times == 0:
				w.WriteHeader(ask(h, last, strings.NewReader("{}")))
			}
		}))
		return ask(h, "203.0.113.1", strings.NewReader("{}"))
	}
	if code := nested(most, false, "203.0.113.1"); code != http.StatusTooManyRequests {
		t.Errorf("one more request while two bodies had not arrived: %d, want 429", code)
	}
	if code := nested(most, false, "203.0.113.2"); code != http.StatusOK {
		t.Errorf("a request from another address meanwhile: %d, want 200", code)
	}
	if code := nested(20, true, "203.0.113.1"); code != http.StatusOK {
		t.Errorf("twenty requests at work whose bodies had arrived: %d, want 200", code)
	}
}
