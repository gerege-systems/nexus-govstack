/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package ai

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// requestError is a refusal the caller can act on: the audio was not audio, the
// prompt was empty. Its words are meant to be read by whoever sent the request.
//
// Everything else — the model refusing, a key that is not set, the network — is
// ours, and the assistant talks to somebody else's service for a living: the
// text of those failures is theirs, arrives unedited, and has already once
// reached a citizen's screen through a different sign-in path
// (auth/handlers.go:467, the bcrypt sentence in the e-ID card). So it is logged
// with the act it belongs to and never rendered.
type requestError struct{ msg, code string }

func (e requestError) Error() string { return e.msg }

// BadRequest marks a refusal as the caller's to read.
func BadRequest(msg string) error { return requestError{msg: msg} }

// CodeImagesOff refuses a picture the AI data policy keeps on the platform.
const CodeImagesOff = "ai_images_off"

// ErrImagesOff is a picture asked about where only the deployment's own model
// may be shown one (llm.PolicyLocal) and the policy is another.
var ErrImagesOff error = requestError{code: CodeImagesOff, msg: "this deployment's AI data policy keeps pictures on the platform"}

// fail answers an assistant failure.
//
// `doing` names the act for the log line — "answer a question", "transcribe
// audio" — so a 502 in somebody's browser can be found in Loki without
// guessing which of the five routes it came from.
//
// ctx is the handler's bounded context (Service.bounded). When its deadline is
// what ended the call, the line says so: the model was not refused and did not
// fail, it was slow, and that is a different thing to go looking for. The
// answer is the same 502 either way, written while the response still can be.
func fail(ctx context.Context, w http.ResponseWriter, err error, doing string) {
	var visible requestError
	if errors.As(err, &visible) {
		httpx.Error(w, http.StatusBadRequest, visible.Error())
		return
	}
	what := "the assistant could not "
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		what = "the assistant ran out of time to "
	}
	slog.ErrorContext(ctx, what+doing, "error", err)
	code, message := reason(err)
	httpx.ErrorCode(w, http.StatusBadGateway, code, message)
}

var upstreamStatus = regexp.MustCompile(`status (\d{3})`)

// reason names what the person can do about a failed model call, never the provider's own
// words (above): the client words it in their language by code (frontend shared/api/error.ts).
//   - ai_balance: the paying account is empty (Token Hub answers 402 / 403 "insufficient").
//   - ai_key: the key was refused (401, or 403 without a balance reason).
//   - ai_busy: the provider is rate limiting (429).
//   - ai_unavailable: anything else.
func reason(err error) (code, message string) {
	text := strings.ToLower(err.Error())
	status := ""
	if m := upstreamStatus.FindStringSubmatch(text); m != nil {
		status = m[1]
	}
	switch {
	case status == "402" || (status == "403" && (strings.Contains(text, "insufficient") || strings.Contains(text, "үлдэгдэл"))):
		return "ai_balance", "Туслахын AI-ийн үлдэгдэл хүрэлцэхгүй байна. Token Hub-аа цэнэглээд дахин оролдоно уу."
	case status == "401" || status == "403":
		return "ai_key", "AI-ийн түлхүүр хүчингүй байна. «Интеграц»-аас Token Hub-ийг дахин холбоно уу."
	case status == "429":
		return "ai_busy", "Туслах одоо ачаалалтай байна. Түр хүлээгээд дахин оролдоно уу."
	}
	return "ai_unavailable", "Туслах одоохондоо хариулж чадахгүй байна. Түр хүлээгээд дахин оролдоно уу."
}
