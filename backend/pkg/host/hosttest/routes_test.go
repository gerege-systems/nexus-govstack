package hosttest_test

import (
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/host/hosttest"
)

func TestAMountIsOneLineAndALeafKeepsItsMethod(t *testing.T) {
	r := chi.NewRouter()
	ok := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	r.Handle("/api/platform/v1/*", ok)
	r.Get("/health", ok)
	r.Post("/health", ok)

	got, err := hosttest.RenderRoutes(r)
	if err != nil {
		t.Fatal(err)
	}
	want := "ANY /api/platform/v1/*\nGET /health\nPOST /health\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
