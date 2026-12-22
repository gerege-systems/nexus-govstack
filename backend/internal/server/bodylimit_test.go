package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/files"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/nexus"
)

// Nothing but a declared upload route is raised: the sign-in routes in
// particular are unauthenticated and keep the default.
func TestRequestBodyLimit(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         int64
	}{
		{http.MethodPost, "/api/v1/auth/login", httpx.DefaultMaxBody},
		{http.MethodPost, "/oauth2/token", httpx.DefaultMaxBody},
		{http.MethodPost, "/api/platform/v1/auth/login", httpx.DefaultMaxBody},
	} {
		if got := requestBodyLimit(httptest.NewRequest(tc.method, tc.path, nil)); got != tc.want {
			t.Errorf("%s %s: limit %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}
}

type uploadProbe struct{}

func (uploadProbe) ID() string                                                 { return "test.body-limit-upload" }
func (uploadProbe) Name() string                                               { return "Upload probe" }
func (uploadProbe) Version() string                                            { return "1.0.0" }
func (uploadProbe) Dependencies() []nexus.Dependency                           { return nil }
func (uploadProbe) Permissions() []nexus.PermissionDefinition                  { return nil }
func (uploadProbe) Menus() []nexus.MenuDefinition                              { return nil }
func (uploadProbe) RegisterRoutes(chi.Router, func(http.Handler) http.Handler) {}
func (uploadProbe) UploadPrefix() string                                       { return "/api/v1/upload-probe/" }

// A module that takes files takes them on its own upload prefix and nowhere
// else: there is no API to raise the limit on.
func TestRequestBodyLimitForAModulesUploads(t *testing.T) {
	nexus.Register(uploadProbe{})
	raised := files.MaxBytes() + httpx.DefaultMaxBody
	for _, tc := range []struct {
		method, path string
		want         int64
	}{
		{http.MethodPost, "/api/v1/upload-probe/files", raised},
		{http.MethodPost, "/api/platform/v1/apps/test.body-limit-upload/ocr", httpx.DefaultMaxBody},
		{http.MethodPost, "/api/platform/v1/apps/test.body-limit-upload-other/ocr", httpx.DefaultMaxBody},
		{http.MethodPost, "/api/platform/v1/apps/some.other/ocr", httpx.DefaultMaxBody},
		{http.MethodGet, "/api/platform/v1/apps/test.body-limit-upload/ocr", httpx.DefaultMaxBody},
	} {
		if got := requestBodyLimit(httptest.NewRequest(tc.method, tc.path, nil)); got != tc.want {
			t.Errorf("%s %s: limit %d, want %d", tc.method, tc.path, got, tc.want)
		}
	}
}
