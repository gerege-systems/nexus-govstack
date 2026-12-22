/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"net/http"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/netguard"
)

// newAssetFetchClient fetches a URL the user typed, without letting it reach
// this deployment's own network.
//
// The guard is the platform's one (netguard): the address is judged after it
// is resolved and before the socket connects, which closes DNS rebinding. And
// redirects are not followed, because a redirect is how an allowed host sends
// a fetch somewhere nobody typed.
func newAssetFetchClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: netguard.Transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// noRedirect leaves a redirect as the answer: the CA never sends one, and
// following it would present this relying party's certificate elsewhere.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
