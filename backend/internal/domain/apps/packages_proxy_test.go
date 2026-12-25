package apps

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/cache/memo"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/catalog"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/nexus"
)

type stubTokens struct{}

func (stubTokens) MintPackageToken(_ context.Context, c auth.UserClaims, appID string) (string, error) {
	return "signed-for-" + appID + "-" + c.UserID, nil
}

// The proxy forwards to a running package only for somebody who has it, keeps
// the session here, and attaches the token to API calls alone.
func TestThePackageProxyForwardsWithoutTheSession(t *testing.T) {
	pool := historyPool(t)
	ctx := context.Background()
	workspaceID, userID, appID, _ := installedApp(t, pool)
	slug := "pkg-" + appID[len(appID)-8:]

	container := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "planted"})
		if strings.HasSuffix(r.URL.Path, ".html") {
			w.Header().Set("Service-Worker-Allowed", "/")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><p>a page</p>"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"path": r.URL.Path, "query": r.URL.RawQuery,
			"cookie": r.Header.Get("Cookie"), "auth": r.Header.Get("Authorization"),
		})
	}))
	defer container.Close()

	ai := NewAppInstaller(pool, nil, "1.0.0")
	app := packageApp(appID, slug, "1.0.0")
	app.Manifest.Package.Public = []string{"/api/v1/verify/", "/page.html"}
	ai.SetCatalog([]catalog.CatalogApp{app})
	h := &Handlers{db: guarded(t), installer: ai, packageTokens: stubTokens{}, appGate: memo.New[bool](time.Minute)}
	router := chi.NewRouter()
	router.HandleFunc("/apps/{slug}/*", h.HandlePackage)
	router.Get("/apps/{slug}/public/*", h.HandlePackagePublic)

	call := func(path, user, workspace string) (int, map[string]string) {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Cookie", "session=secret")
		req.Header.Set("Authorization", "Bearer forged")
		req = req.WithContext(inWorkspace(workspace, user))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	if code, _ := call("/apps/"+slug+"/api/x", userID, workspaceID); code != http.StatusServiceUnavailable {
		t.Fatalf("a package that is not running yet answered %d, want 503", code)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO platform.packages (app_id, slug, desired_version, desired_manifest, status, endpoint)
		VALUES ($1, $2, '1.0.0', '{}', 'RUNNING', $3)`, appID, slug, container.URL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM platform.packages WHERE app_id = $1`, appID) })

	code, got := call("/apps/"+slug+"/api/contracts?page=2", userID, workspaceID)
	if code != http.StatusOK || got["path"] != "/api/contracts" || got["query"] != "page=2" {
		t.Fatalf("api call: %d %v", code, got)
	}
	if got["cookie"] != "" {
		t.Error("the session cookie reached the package")
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/apps/"+slug+"/api/x", nil)
	router.ServeHTTP(rec, req.WithContext(inWorkspace(workspaceID, userID)))
	if rec.Header().Get("Set-Cookie") != "" {
		t.Error("a package set a cookie on the platform's origin")
	}
	if got["auth"] != "Bearer signed-for-"+appID+"-"+userID {
		t.Errorf("the package got %q, not the token signed for it", got["auth"])
	}

	_, got = call("/apps/"+slug+"/ui/entry.js", userID, workspaceID)
	if got["path"] != "/ui/entry.js" || got["auth"] != "" {
		t.Errorf("a screen request: %v", got)
	}

	// A path that climbs out of ui/ or api/ is not the package's to serve, and
	// an api/ prefix on it does not earn a token: written out or escaped.
	for _, p := range []string{"ui/../admin", "api/../admin", "ui/%2e%2e/admin", "api/%2E%2E/x", "ui//x", `ui/..\admin`, "ui/%5c..%5cadmin"} {
		if code, got := call("/apps/"+slug+"/"+p, userID, workspaceID); code != http.StatusNotFound || got["path"] != "" {
			t.Errorf("%s reached the package: %d %v", p, code, got)
		}
	}

	req = httptest.NewRequest(http.MethodGet, "/apps/"+slug+"/public/api/v1/verify/X1", nil)
	req.Header.Set("Cookie", "session=secret")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var public map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &public)
	if rec.Code != http.StatusOK || public["path"] != "/public/api/v1/verify/X1" || public["cookie"] != "" || public["auth"] != "" {
		t.Errorf("an anonymous public read: %d %v", rec.Code, public)
	}

	anonymous := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	sandboxed := func(rec *httptest.ResponseRecorder) bool {
		return slices.Contains(rec.Header().Values("Content-Security-Policy"), packageDocumentCSP)
	}
	badPaths := map[string]string{
		"a path that climbs out of a declared one": "/apps/" + slug + "/public/api/v1/verify/../../admin",
		"an empty segment":                         "/apps/" + slug + "/public/api/v1/verify//x",
	}

	// apps.isolation = enforce: an undeclared path is a 404, a document is sandboxed.
	t.Setenv("APPS_ISOLATION", "enforce")
	page := anonymous("/apps/" + slug + "/public/page.html")
	if page.Code != http.StatusOK || !sandboxed(page) {
		t.Errorf("a package's public page: %d, policies %q; want it sandboxed", page.Code, page.Header().Values("Content-Security-Policy"))
	}
	if page.Header().Get("Service-Worker-Allowed") != "" {
		t.Error("a package widened where a service worker of the platform's origin reaches")
	}
	if rec := anonymous("/apps/" + slug + "/public/admin"); rec.Code != http.StatusNotFound {
		t.Errorf("under enforce a path the manifest does not declare public answered %d, want 404", rec.Code)
	}
	for why, path := range badPaths {
		if rec := anonymous(path); rec.Code != http.StatusNotFound {
			t.Errorf("%s answered %d, want 404", why, rec.Code)
		}
	}
	if w := ai.IsolationWarnings(); len(w) != 0 {
		t.Errorf("under enforce the console was warned: %q", w)
	}

	// apps.isolation = warn, the default: both are served as before and reported.
	t.Setenv("APPS_ISOLATION", "warn")
	page = anonymous("/apps/" + slug + "/public/page.html")
	if page.Code != http.StatusOK || sandboxed(page) {
		t.Errorf("under warn a public page: %d, policies %q; want it as before", page.Code, page.Header().Values("Content-Security-Policy"))
	}
	if page.Header().Get("Service-Worker-Allowed") != "" {
		t.Error("under warn a package widened where a service worker of the platform's origin reaches")
	}
	var undeclared map[string]string
	rec = anonymous("/apps/" + slug + "/public/admin")
	_ = json.Unmarshal(rec.Body.Bytes(), &undeclared)
	if rec.Code != http.StatusOK || undeclared["path"] != "/public/admin" {
		t.Errorf("under warn an undeclared public path: %d %v; want it forwarded", rec.Code, undeclared)
	}
	for why, path := range badPaths {
		if rec := anonymous(path); rec.Code != http.StatusNotFound {
			t.Errorf("under warn %s answered %d, want 404", why, rec.Code)
		}
	}
	warnings := strings.Join(ai.IsolationWarnings(), "\n")
	for _, rule := range []string{rulePublicPath, ruleDocument} {
		if !strings.Contains(warnings, "("+rule+"): "+appID+" — ") {
			t.Errorf("the console's warnings do not name %s for %s: %q", rule, appID, warnings)
		}
	}

	if _, err := pool.Exec(ctx, `UPDATE platform.packages SET wanted = FALSE WHERE app_id = $1`, appID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/apps/" + slug + "/public/api/v1/verify/X1", "/apps/" + slug + "/public/admin"} {
		if rec := anonymous(path); rec.Code != http.StatusNotFound {
			t.Errorf("a package nobody here has installed answered a stranger at %s with %d, want 404", path, rec.Code)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE platform.packages SET wanted = TRUE WHERE app_id = $1`, appID); err != nil {
		t.Fatal(err)
	}

	for why, path := range map[string]string{
		"a path outside api/ and ui/": "/apps/" + slug + "/healthz",
		"an unknown slug":             "/apps/nobody-has-this/api/x",
	} {
		if code, _ := call(path, userID, workspaceID); code != http.StatusNotFound {
			t.Errorf("%s answered %d, want 404", why, code)
		}
	}
	other, _, _, _ := installedApp(t, pool)
	if code, _ := call("/apps/"+slug+"/api/x", userID, other); code != http.StatusNotFound {
		t.Errorf("a workspace without the app answered %d, want 404", code)
	}
}

// Whatever a package's container answers — a second type, an early 1xx, a
// trailer, a second copy of a header — its page opens in an opaque origin and
// the platform's own headers stay as they were.
func TestAPackageAnswerKeepsThePlatformsHeaders(t *testing.T) {
	pool := historyPool(t)
	ctx := context.Background()
	workspaceID, userID, appID, _ := installedApp(t, pool)
	slug := "pkg-" + appID[len(appID)-8:]
	container := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ui/two-types":
			w.Header()["Content-Type"] = []string{"text/plain", "text/html; charset=utf-8"}
		case "/ui/a-list-of-types":
			w.Header().Set("Content-Type", "text/plain, text/html")
		case "/ui/early":
			w.Header().Set("Set-Cookie", "session=planted; Path=/")
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Del("Set-Cookie")
			w.Header().Set("Content-Type", "unknown/unknown")
		case "/ui/trailer":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Trailer", "Content-Security-Policy")
			defer func() {
				w.Header().Set("Content-Security-Policy", "default-src *")
				w.Header().Set(http.TrailerPrefix+"Set-Cookie", "session=planted; Path=/")
			}()
		case "/ui/again":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Permissions-Policy", "camera=*")
			w.Header().Set("X-Content-Type-Options", "none")
			w.Header().Set("X-Frame-Options", "ALLOWALL")
			w.Header().Set("Content-Security-Policy", "default-src *")
		}
		_, _ = w.Write([]byte("<!doctype html><p>a page</p>"))
	}))
	defer container.Close()

	ai := NewAppInstaller(pool, nil, "1.0.0")
	ai.SetCatalog([]catalog.CatalogApp{packageApp(appID, slug, "1.0.0")})
	h := &Handlers{db: guarded(t), installer: ai, packageTokens: stubTokens{}, appGate: memo.New[bool](time.Minute)}
	router := chi.NewRouter()
	router.HandleFunc("/apps/{slug}/*", h.HandlePackage)
	if _, err := pool.Exec(ctx, `INSERT INTO platform.packages (app_id, slug, desired_version, desired_manifest, status, endpoint)
		VALUES ($1, $2, '1.0.0', '{}', 'RUNNING', $3)`, appID, slug, container.URL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM platform.packages WHERE app_id = $1`, appID) })
	t.Setenv("APPS_ISOLATION", "enforce")

	// A real server: what a 1xx and a trailer do to the headers is net/http's.
	platformHeaders := http.Header{}
	front := httptest.NewServer(security.HeadersMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		platformHeaders = w.Header().Clone()
		who := auth.UserClaims{UserID: userID, WorkspaceID: workspaceID}
		router.ServeHTTP(w, r.WithContext(nexus.WithWorkspaceID(nexus.WithUser(r.Context(), who), workspaceID)))
	})))
	defer front.Close()

	for _, page := range []string{"two-types", "a-list-of-types", "early", "trailer", "again"} {
		early := 0
		req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			Got1xxResponse: func(int, textproto.MIMEHeader) error { early++; return nil },
		}), http.MethodGet, front.URL+"/apps/"+slug+"/ui/"+page, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || !strings.Contains(string(body), "a page") {
			t.Fatalf("%s: %d %q, %v", page, res.StatusCode, body, err)
		}
		policies := res.Header.Values("Content-Security-Policy")
		if !slices.Contains(policies, packageDocumentCSP) || !slices.Contains(policies, platformHeaders.Get("Content-Security-Policy")) {
			t.Errorf("%s: policies %q; want the platform's own and the sandbox", page, policies)
		}
		for _, name := range []string{"X-Content-Type-Options", "X-Frame-Options", "Permissions-Policy"} {
			if got := res.Header.Values(name); !slices.Equal(got, platformHeaders.Values(name)) {
				t.Errorf("%s: %s is %q, want the platform's %q", page, name, got, platformHeaders.Values(name))
			}
		}
		if early != 0 || len(res.Trailer) != 0 {
			t.Errorf("%s: %d early responses and the trailers %v were passed on", page, early, res.Trailer)
		}
	}
}

// Which responses open as a page, and which paths reach the package as written.
func TestAPackageDocumentIsSandboxedAndItsPathsAreClean(t *testing.T) {
	for contentType, document := range map[string]bool{
		"text/html; charset=utf-8": true,
		"image/svg+xml":            true,
		"application/atom+xml":     true,
		"":                         true,
		"unknown/unknown":          true,
		"text/plain, text/html":    true,
		"application/json":         false,
		"text/javascript":          false,
		"application/pdf":          false,
		"image/png":                false,
	} {
		if got := isDocument(contentType); got != document {
			t.Errorf("isDocument(%q) = %v, want %v", contentType, got, document)
		}
	}
	for path, clean := range map[string]bool{
		"/":                 true,
		"/verify/":          true,
		"/verify/X1":        true,
		"/verify/../ui":     false,
		"/verify/./X1":      false,
		"/verify//X1":       false,
		`/verify\..\ui`:     false,
		"/verify/%2e%2e/ui": false,
		"/verify/%2E/X1":    false,
		"/verify/%5c":       false,
		"/verify/%zz":       false,
		"/verify/a%20b":     true,
	} {
		if got := cleanPath(path); got != clean {
			t.Errorf("cleanPath(%q) = %v, want %v", path, got, clean)
		}
	}
	for policy, own := range map[string]bool{
		"sandbox allow-scripts":                   true,
		"default-src 'self'; Sandbox allow-forms": true,
		"sandbox": true,
		"sandbox allow-scripts allow-same-origin":      false,
		"default-src 'self'":                           false,
		"script-src 'self' https://sandbox.example.mn": false,
	} {
		header := http.Header{}
		header.Add("Content-Security-Policy", policy)
		if got := sandboxedByItself(header); got != own {
			t.Errorf("sandboxedByItself(%q) = %v, want %v", policy, got, own)
		}
	}
}
