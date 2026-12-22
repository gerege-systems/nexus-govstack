package auth

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReportSignInFailureHidesInternalReasons(t *testing.T) {
	rec := httptest.NewRecorder()
	ReportSignInFailure(rec, errors.New("bcrypt: password length exceeds 72 bytes"))
	if rec.Code != 500 {
		t.Errorf("internal failure answered %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "bcrypt") {
		t.Errorf("internal reason reached the caller: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	ReportSignInFailure(rec, NewSignInError("e-ID identity is verified but account provisioning is disabled"))
	if rec.Code != 403 {
		t.Errorf("caller-facing failure answered %d, want 403", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "account provisioning is disabled") {
		t.Errorf("caller-facing reason was suppressed: %s", rec.Body.String())
	}
}
