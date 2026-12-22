/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package identity

import (
	"context"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/secrethash"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
	"github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

// A push by registration number lands on the citizen's phone whoever typed the
// number. The per-address sign-in budget does not protect the citizen: an
// attacker with a few addresses can keep somebody's phone ringing until they
// approve one out of habit. So the number carries its own budget too.
//
// It used to be one budget per number — three pushes in ten minutes — and that
// was a lock-out: anybody who knew a registration number could spend its three
// and the citizen could not sign in by push until the window passed, again and
// again. Now the tight budget belongs to the number *from one address*, so the
// person who spends it spends only their own, and a looser ceiling per number
// across all addresses keeps the phone from being rung by many. An attacker
// needs pushCeiling/pushBurst addresses to lock a citizen out, where one used
// to do; the ceiling is what bounds the spam, and it is still a ceiling a real
// citizen retrying a missed notification never reaches.
const (
	pushBurst   = 3
	pushCeiling = 10
	pushWindow  = 10 * time.Minute
)

// pushLimiter is the per-replica half of the budget: (number, address) and the
// number alone.
type pushLimiter struct {
	pair    *security.IPRateLimiter
	ceiling *security.IPRateLimiter
}

func newPushLimiter() *pushLimiter {
	return &pushLimiter{
		pair:    security.NewIPRateLimiter(rate.Every(pushWindow/pushBurst), pushBurst),
		ceiling: security.NewIPRateLimiter(rate.Every(pushWindow/pushCeiling), pushCeiling),
	}
}

// sharedPushLimiter is the deployment-wide half; either field may be nil
// (no Redis), and a nil one allows.
type sharedPushLimiter struct {
	pair    *security.SharedLimiter
	ceiling *security.SharedLimiter
}

// UseSharedPushLimiter adds the deployment-wide budgets, so that replicas do
// not each grant their own. It takes the Redis client (nil leaves the
// per-replica budgets alone) because the two budgets are this package's to size.
func (h *Handlers) UseSharedPushLimiter(client *redis.Client) {
	h.pushShared = sharedPushLimiter{
		pair:    security.NewSharedLimiter(client, "eid-push", pushBurst, pushWindow),
		ceiling: security.NewSharedLimiter(client, "eid-push-id", pushCeiling, pushWindow),
	}
}

// pushKey names a registration number in a limiter without holding it: the
// limiter's keys can reach Redis, and a national identifier has no business
// there in the clear.
func pushKey(nationalID string) string {
	return secrethash.Hex("eid-push:" + strings.ToUpper(strings.TrimSpace(nationalID)))[:32]
}

// allowPush reports whether another push may go to this number from this
// client address. The pair is asked first, so a caller who has spent their own
// budget stops spending the number's ceiling too.
func (h *Handlers) allowPush(ctx context.Context, nationalID, clientIP string) bool {
	id := pushKey(nationalID)
	pair := id + ":" + security.RateLimitKey(clientIP)
	if h.pushLocal != nil {
		if !h.pushLocal.pair.GetLimiter(pair).Allow() || !h.pushLocal.ceiling.GetLimiter(id).Allow() {
			return false
		}
	}
	if allowed, _ := h.pushShared.pair.Allow(ctx, pair); !allowed {
		return false
	}
	allowed, _ := h.pushShared.ceiling.Allow(ctx, id)
	return allowed
}
