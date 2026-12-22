/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"time"
)

// TitleTimeout bounds naming a conversation: a slow model leaves the
// question's own first words as its title rather than holding the answer.
const TitleTimeout = 8 * time.Second

// Title names a conversation from its first question and answer (CopilotService.Title).
func (s *Service) Title(ctx context.Context, question, answer string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, TitleTimeout)
	defer cancel()
	return s.copilot.Title(ctx, question, answer)
}
