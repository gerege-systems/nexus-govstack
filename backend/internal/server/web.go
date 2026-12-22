/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

// webShell serves the React shell (web/, built to web/dist) from dir, on the
// API's own origin: the session cookie and the CSRF check need the page and
// the API to be one site, and one origin is also the simplest thing to run.
//
// A file that exists is served — /assets/ cached for good, since its name is
// its content's hash — and any other address that is not the API's is the
// shell's own (/c/…, /admin), answered with index.html, never cached, so a
// release is picked up on the next load. Unknown /api/ addresses stay 404 JSON.
func webShell(dir string) http.Handler {
	root := os.DirFS(dir)
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || !shellPath(r.URL.Path) {
			httpx.Error(w, http.StatusNotFound, "not found")
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if info, err := fs.Stat(root, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			} else if !errors.Is(err, fs.ErrNotExist) && err != nil {
				httpx.ServerError(w, r, err, "the page could not be read")
				return
			}
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, root, "index.html")
	})
}

// shellPath reports whether an address may be the shell's: everything but the
// API's and the protocols' own trees.
func shellPath(p string) bool {
	for _, prefix := range []string{"/api/", "/oauth2/", "/.well-known/", "/mcp", "/metrics", "/health", "/ready", "/r/"} {
		if strings.HasPrefix(p, prefix) {
			return false
		}
	}
	return true
}

// artifactPage is the frame an answer's HTML or SVG runs in (web/src/chat:
// Preview). It holds nothing but a loader: the shell posts the document to it
// once it says it is ready, and the loader writes it in, then says how tall
// the document is whenever that changes, for the shell to size the frame. Served under
// security.ArtifactPath's own policy, never with the shell's cookies in reach:
// the frame is sandboxed, so its origin is opaque.
func artifactPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Never cached: an old loader would outlive the shell that speaks to it.
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write([]byte(artifactLoader))
}

const artifactLoader = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Artifact</title></head><body><script>
addEventListener("message", function (e) {
  if (e.source !== parent || !e.data || typeof e.data.html !== "string") return;
  var html = /^\s*<!doctype/i.test(e.data.html) ? e.data.html : "<!doctype html>" + e.data.html;
  document.open(); document.write(html); document.close();
  var tell = function () { parent.postMessage({ artifact: "height", height: document.documentElement.getBoundingClientRect().height }, "*"); };
  new ResizeObserver(tell).observe(document.body);
  tell();
}, { once: true });
parent.postMessage({ artifact: "ready" }, "*");
</script></body></html>`
