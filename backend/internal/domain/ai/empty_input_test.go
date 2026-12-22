package ai

import (
	"context"
	"errors"
	"testing"
)

// Nothing to ask is the caller's mistake: 400 in words, not a 502 that blames
// the assistant and an error line in the log.
func TestABlankPromptIsTheCallersToFix(t *testing.T) {
	_, err := NewCopilotService(nil).Query(context.Background(), CopilotRequest{Prompt: "   "})
	var visible requestError
	if err == nil || !errors.As(err, &visible) {
		t.Errorf("a whitespace prompt failed as %v, not as a request error", err)
	}
}
