/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// toolTokens keeps the access token the assistant last minted for an app in a
// person's name, so a conversation does not store a token row per question.
var toolTokens = struct {
	sync.Mutex
	held map[string]heldToken
}{held: map[string]heldToken{}}

type heldToken struct {
	value   string
	expires time.Time
}

// ToolToken is the access token the assistant calls an app's tools with
// (catalog.ExternalSpec.MCPURL), in the person's name, in their workspace.
//
// Only for what is let in already: the person's own grant or their
// workspace's covers every scope asked, or ErrConsentRequired — the assistant
// never asks for consent, it leaves the app's tools out. Checked on every
// call, a held token included, so a withdrawn grant ends the tools at once.
// Never a refresh token. The caller (apps.AssistantTools) has already held
// the client to the app that names it.
func (s *SSOProvider) ToolToken(ctx context.Context, workspaceID, userID, clientID string, scopes []string) (string, error) {
	client, err := s.store.GetClient(ctx, clientID)
	if err != nil || client == nil || client.Disabled {
		return "", ErrLaunchRefused
	}
	scopes = slices.DeleteFunc(slices.Clone(scopes), func(scope string) bool { return scope == "offline_access" })
	for _, scope := range scopes {
		if !slices.Contains(client.Scopes, scope) {
			return "", ErrLaunchRefused
		}
	}
	_, granted, err := s.store.Granted(ctx, workspaceID, userID, clientID)
	if err != nil {
		return "", fmt.Errorf("read the grant: %w", err)
	}
	if !isSubset(scopes, granted) {
		return "", ErrConsentRequired
	}

	key := strings.Join([]string{workspaceID, userID, clientID, strings.Join(scopes, " ")}, "|")
	now := time.Now()
	toolTokens.Lock()
	held, ok := toolTokens.held[key]
	toolTokens.Unlock()
	// A held token is reused only while it is still live in the database: a
	// withdrawal on any replica revokes it there (Withdraw), and a fresh grant
	// after that must not inherit a dead token from this process's memory.
	if ok && held.expires.After(now.Add(time.Minute)) {
		if row, err := s.store.GetToken(ctx, held.value, tokenTypeAccess); err == nil && row.RevokedAt == nil {
			return held.value, nil
		}
	}
	minted := s.newTokenSet(client, workspaceID, &userID, scopes, nil, nil, nil, now)
	if _, err := s.store.SaveToken(ctx, minted.accessRow); err != nil {
		return "", fmt.Errorf("store a tool token: %w", err)
	}
	toolTokens.Lock()
	toolTokens.held[key] = heldToken{value: minted.access, expires: minted.accessRow.ExpiresAt}
	toolTokens.Unlock()
	return minted.access, nil
}
