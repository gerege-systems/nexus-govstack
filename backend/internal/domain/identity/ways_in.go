/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Who may change an account's ways in: link an e-ID or a provider, or take one
 * off. The rule is the one a passkey and an authenticator app are added by.
 */

package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/federation"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

// signInChecks is what auth.SessionStore knows of the sign-in behind a session.
type signInChecks interface {
	SignedInRecently(ctx context.Context, token string, within time.Duration, methods []string) (bool, error)
	MayAddFactor(ctx context.Context, token, userID string) (bool, error)
}

// secondFactorRequired refuses a session signed in without a way in that
// proves possession, when the account has one (auth.SessionStore.MayAddFactor).
const secondFactorRequired = "second_factor_required"

// waysInRefusal is why the session behind r may not change userID's ways in,
// as a code the shell words; empty when it may.
//
// A linked identity opens the account from then on, and an e-ID also passes
// every gate that asks for a second factor. A session alone does not say that
// its holder is the owner, so it has to have been signed in within a passkey's
// window and, once the account has a factor, with one. An account that has
// none adds its first from any fresh sign-in.
func (h *Handlers) waysInRefusal(r *http.Request, userID string) (string, error) {
	if h.signIns == nil {
		return "", errors.New("identity: no session store is configured")
	}
	token := auth.TokenFromRequest(r)
	fresh, err := h.signIns.SignedInRecently(r.Context(), token, auth.PasskeySignInWindow, signInMethods())
	if err != nil {
		return "", err
	}
	if !fresh {
		return nexus.FreshSignInRequiredCode, nil
	}
	may, err := h.signIns.MayAddFactor(r.Context(), token, userID)
	if err != nil {
		return "", err
	}
	if !may {
		return secondFactorRequired, nil
	}
	return "", nil
}

// signInMethods are auth.StrongSignInMethods and the buttons it cannot know:
// the peers and a distribution's own. Somebody whose only way in is one of
// those would otherwise be told to sign in again for ever.
func signInMethods() []string {
	methods := slices.Clone(auth.StrongSignInMethods)
	for _, s := range federation.Peers() {
		methods = append(methods, s.Key)
	}
	for _, b := range buttons {
		methods = append(methods, b.Key)
	}
	return methods
}

// mayChangeWaysIn is waysInRefusal for a fetch: the refusal is written.
func (h *Handlers) mayChangeWaysIn(w http.ResponseWriter, r *http.Request, userID string) bool {
	code, err := h.waysInRefusal(r, userID)
	switch {
	case err != nil:
		httpx.ServerError(w, r, err, "could not check the session")
	case code == secondFactorRequired:
		httpx.ErrorCode(w, http.StatusForbidden, code, "changing the ways in needs a sign-in with a passkey, e-ID or authenticator app you already have")
	case code != "":
		httpx.ErrorCode(w, http.StatusForbidden, code, "changing the ways in needs a fresh sign-in")
	default:
		return true
	}
	return false
}

// linkRefusal is waysInRefusal for a navigation: the reason it is sent back
// with, empty when the session may link.
func (h *Handlers) linkRefusal(r *http.Request, userID string) string {
	code, err := h.waysInRefusal(r, userID)
	if err != nil {
		slog.ErrorContext(r.Context(), "could not check whether a session may link a way in", "user_id", userID, "error", err)
		return "provisioning_failed"
	}
	return code
}
