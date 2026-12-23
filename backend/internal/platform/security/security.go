package security

import (
	"net/http"
	"os"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/catalog"
)

// PagesPrefix is where modules' own pages are mounted; see nexus.PageServer.
const PagesPrefix = "/r/"

// ArtifactPath is the page an answer's HTML or SVG is drawn in
// (server.artifactPage): framed by the shell with sandbox="allow-scripts",
// so it runs at an opaque origin, and kept off the network by its own policy.
const ArtifactPath = "/artifact"

// artifactCSP lets an artifact's own inline script and style run and nothing
// else: no request leaves it (default-src 'none', no connect, form or base),
// it is a sandbox whatever frame it is put in, and only this origin frames it.
const artifactCSP = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
	"img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"

// baseCSP confines scripts to this origin. 'wasm-unsafe-eval' lets a page of
// this origin compile WebAssembly (a distribution's end-to-end encrypted chat
// runs its crypto engine as a WebAssembly module in a Web Worker); it admits
// no JavaScript eval, new Function or string timers, and no inline script.
// base-uri and form-action are not covered by default-src: without them an
// injected <base> or <form> would point the page's relative links or a form
// somewhere else.
const baseCSP = "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; " +
	"base-uri 'none'; form-action 'self'"

// HeadersMiddleware injects HTTP security headers onto every response.
//
// Three headers are absent on purpose:
//
//   - X-XSS-Protection. Browsers have removed the filter it switched on, and
//     in the ones that still have it "1; mode=block" is itself a way to make a
//     page misbehave. The content security policy below is what does that job.
//   - Cross-Origin-Opener-Policy. It is honoured on redirects too, and
//     /oauth2/auth is a browser destination that answers with redirects: a
//     relying party or an app's tab that opens it in a popup would lose the
//     opener it is waiting on.
//   - Cross-Origin-Resource-Policy. This router also serves files and images,
//     and which origins embed them (an app's tab, the developer and
//     assistant hosts) is not something a blanket header can know. A handler
//     that knows its answer is same-origin only may set it itself.
func HeadersMiddleware(next http.Handler) http.Handler {
	isProd := config.IsProduction()
	// An app's tab is a frame of another site (web/src/apps/Tab.tsx), at an
	// address the manifest rules hold to https — or, outside production, to this
	// machine. Without a frame-src, default-src 'self' keeps every tab blank.
	frames := "; frame-src 'self' https:"
	if !isProd {
		frames += " http://localhost:* http://127.0.0.1:*"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		// A module's own pages (nexus.PageServer) are drawn in a frame of the
		// shell, so /r/ — and only /r/ — may be framed, and only by this
		// origin. Everything else stays unframeable. A module page may use the
		// camera of this origin — a scan screen reads pack and door codes — when
		// the shell's frame allows it (module-frame.tsx: allow="camera").
		if r.URL.Path == ArtifactPath {
			h.Set("X-Frame-Options", "SAMEORIGIN")
			h.Set("Content-Security-Policy", artifactCSP)
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=(), clipboard-read=()")
		} else if strings.HasPrefix(r.URL.Path, PagesPrefix) {
			h.Set("X-Frame-Options", "SAMEORIGIN")
			h.Set("Content-Security-Policy", baseCSP+"; frame-ancestors 'self'")
			h.Set("Permissions-Policy", "camera=(self), microphone=(), geolocation=(), payment=()")
		} else {
			h.Set("X-Frame-Options", "DENY")
			h.Set("Content-Security-Policy", baseCSP+frames+"; frame-ancestors 'none'")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		}

		// An answer of the API is the caller's own data: no shared cache (a
		// CDN, a proxy) keeps it. A handler that means to be cached says so.
		if strings.HasPrefix(r.URL.Path, "/api/") && h.Get("Cache-Control") == "" {
			h.Set("Cache-Control", "no-store")
		}

		if isProd {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}

		next.ServeHTTP(w, r)
	})
}

// IsValidSlug reports whether a slug is one the catalogue would accept.
//
// The rule moved to `backend/pkg/catalog` with the schema it belongs to: a slug
// is a store URL segment and a manifest filename, so what counts as one is part
// of the app-store contract rather than of this deployment's hardening. This
// forwards, because two packages each with their own idea of a valid slug would
// disagree exactly once — on the app that could be published and not installed.
func IsValidSlug(slug string) bool { return catalog.IsValidSlug(slug) }

// SafeCORSOrigins returns whitelist of origins based on environment.
//
// ALLOWED_ORIGINS is a comma-separated list, and people write it the way people
// write lists: "https://a.mn, https://b.mn". Splitting on the comma alone kept
// the leading space, and an origin with a space in it matches no Origin header
// ever sent, so every entry after the first was silently denied — a CORS
// failure in the browser with nothing wrong in the logs.
func SafeCORSOrigins() []string {
	origins := make([]string, 0)
	for _, origin := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			origins = append(origins, origin)
		}
	}
	if len(origins) > 0 {
		return origins
	}
	return []string{"http://localhost:3000", "http://127.0.0.1:3000"}
}
