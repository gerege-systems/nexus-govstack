// Command notes is Nexus's first first-party app, built on exactly the
// contract a third party's app gets (docs/APPS.md): it runs on its own site,
// opens as a tab in the shell (the launch token, checked against the
// platform's JWKS), and offers the assistant its tools over MCP (access
// tokens the platform issued to it, checked by introspection). It holds no
// session of its own and trusts no header the browser could set.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/appsdk"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed web
var web embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

// EnvClientID is the app's client at the platform (the manifest's sso_client_id).
const EnvClientID = "NOTES_CLIENT_ID"

// checker is what the app asks the platform: appsdk.Verifier.
type checker interface {
	Verify(ctx context.Context, token string) (appsdk.Caller, error)
	Introspect(ctx context.Context, token string) (appsdk.Caller, error)
}

func main() {
	if err := run(); err != nil {
		slog.Error("notes stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	verifier, err := appsdk.NewVerifier(os.Getenv(EnvClientID))
	if err != nil {
		return err
	}
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	sub, _ := fs.Sub(migrations, "migrations")
	if err := appsdk.Migrate(ctx, db, sub); err != nil {
		return err
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8095"
	}
	server := &http.Server{Addr: ":" + port, Handler: handler(store{db}, verifier, os.Getenv(appsdk.EnvIssuer)), ReadHeaderTimeout: 10 * time.Second}
	slog.Info("notes listening", "port", port)
	// The platform calls the tools over https only (catalog: mcp_url), so a
	// deployment without a TLS-terminating proxy in front serves it here.
	if cert, key := os.Getenv("TLS_CERT_FILE"), os.Getenv("TLS_KEY_FILE"); cert != "" && key != "" {
		return server.ListenAndServeTLS(cert, key)
	}
	return server.ListenAndServe()
}

// handler is the app: its tab, the tab's API and its tools.
func handler(s store, check checker, issuer string) http.Handler {
	files, _ := fs.Sub(web, "web")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	host := origin(issuer)
	mux.HandleFunc("GET /config.json", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, http.StatusOK, map[string]string{"sdk": host + "/app-sdk.js", "host": host})
	})
	mux.Handle("GET /", http.FileServerFS(files))
	tab := func(next func(http.ResponseWriter, *http.Request, Owner)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			caller, err := check.Verify(r.Context(), token)
			if token == "" || err != nil || caller.WorkspaceID == "" {
				answer(w, http.StatusUnauthorized, map[string]string{"error": "sign in again"})
				return
			}
			next(w, r, Owner{Workspace: caller.WorkspaceID, User: caller.UserID})
		}
	}
	mux.HandleFunc("GET /api/notes", tab(func(w http.ResponseWriter, r *http.Request, o Owner) {
		notes, err := s.list(r.Context(), o, 200)
		if err != nil {
			fail(w, err)
			return
		}
		answer(w, http.StatusOK, map[string]any{"notes": notes})
	}))
	mux.HandleFunc("POST /api/notes", tab(func(w http.ResponseWriter, r *http.Request, o Owner) {
		var body struct {
			Body string `json:"body"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<15)).Decode(&body) != nil {
			answer(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
		note, err := s.add(r.Context(), o, body.Body)
		if errors.Is(err, ErrEmpty) || errors.Is(err, ErrTooLong) {
			answer(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err != nil {
			fail(w, err)
			return
		}
		answer(w, http.StatusCreated, note)
	}))
	mux.HandleFunc("DELETE /api/notes/{id}", tab(func(w http.ResponseWriter, r *http.Request, o Owner) {
		found, err := s.remove(r.Context(), o, r.PathValue("id"))
		switch {
		case err != nil:
			fail(w, err)
		case !found:
			answer(w, http.StatusNotFound, map[string]string{"error": "no such note"})
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.Handle("POST /mcp", mcp{store: s, check: check})
	return secure(mux, host)
}

// origin is scheme://host of an address, or "" when it has none.
func origin(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// secure sets the app's own headers: the platform's shell frames it, nobody
// else does — a page that framed it could otherwise hand it a host and a
// launch token of its own choosing, and keep what the person types.
func secure(next http.Handler, host string) http.Handler {
	ancestors := "'none'"
	if host != "" {
		ancestors = host
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "frame-ancestors "+ancestors+"; default-src 'self'; script-src 'self' "+host+"; connect-src 'self'; object-src 'none'; base-uri 'none'")
		next.ServeHTTP(w, r)
	})
}

func answer(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	slog.Error("notes: a request failed", "error", err)
	answer(w, http.StatusInternalServerError, map[string]string{"error": "something went wrong"})
}
