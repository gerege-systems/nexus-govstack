/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The proxy in front of a package app. See docs/PACKAGES.md.
 */

package apps

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/govstack-mn/nexus-govstack/backend/internal/domain/auth"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/dbguard"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/httpx"
	"github.com/govstack-mn/nexus-govstack/backend/internal/platform/security"
)

// PackageTokens signs the token a forwarded request carries. The SSO provider
// is the one implementation.
type PackageTokens interface {
	MintPackageToken(ctx context.Context, claims auth.UserClaims, appID string) (string, error)
}

// AttachPackageTokens wires the SSO provider in once both exist.
func (h *Handlers) AttachPackageTokens(t PackageTokens) { h.packageTokens = t }

// HandlePackage forwards /api/v1/apps/<slug>/{api,ui}/… to the package's
// container, for a signed-in person who has the app installed — their
// workspace's installation or their own.
//
// What crosses: the path under the slug, the method, the body and the
// headers, less the session. The person's cookies stay here; an API request
// carries instead a token signed for this app alone. Anything else under the
// slug is not the package's to serve and is a 404.
func (h *Handlers) HandlePackage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	claims, err := auth.UserFromContext(ctx)
	if err != nil {
		httpx.Error(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	slug := chi.URLParam(r, "slug")
	rest := chi.URLParam(r, "*")
	api := strings.HasPrefix(rest, "api/")
	// Clean before the prefix means anything: ui/../admin starts with ui/ and
	// reaches neither.
	if !security.IsValidSlug(slug) || !cleanPath("/"+rest) || (!api && !strings.HasPrefix(rest, "ui/")) {
		httpx.Error(w, http.StatusNotFound, "not found")
		return
	}
	app, ok := h.installer.GetAppBySlug(slug)
	if !ok || !app.Manifest.IsPackage() {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	allowed, err := h.NewExternalAppGate().allowApp(ctx, claims.WorkspaceID, claims.UserID, app)
	if err != nil {
		slog.Error("packages: could not check an installation", "app_id", app.ID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not open the app")
		return
	}
	if !allowed {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}

	token := ""
	if api {
		if h.packageTokens == nil {
			httpx.Error(w, http.StatusServiceUnavailable, "sign-in for this app is not available")
			return
		}
		if token, err = h.packageTokens.MintPackageToken(ctx, claims, app.ID); err != nil {
			slog.Error("packages: could not sign a request", "app_id", app.ID, "error", err)
			httpx.Error(w, http.StatusForbidden, "this application cannot be opened")
			return
		}
	}

	h.forward(w, r, app.ID, "/"+rest, token)
}

// HandlePackagePublic forwards /api/v1/apps/<slug>/public/… to the package
// without a session and without a token: whatever the package serves to
// anybody, a verification page. A route of its own that wants a caller
// refuses there for want of a token, as a gated route does on the platform.
//
// Only a path the manifest declares public (package.public), and only while
// somebody here has the package installed and enabled (platform.packages
// wanted, which follows every install). An anonymous request belongs to no
// workspace, so the deployment's installations are the ones it can be held
// to: a package nobody here chose answers nobody here.
//
// An undeclared path is refused under apps.isolation = enforce (the default).
// Under warn — set by a distribution whose packages have not declared their
// pages yet — it is forwarded as before and reported (rulePublicPath). The installation check
// and the path checks hold either way: neither turns away a page a package
// that runs here serves.
func (h *Handlers) HandlePackagePublic(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	slug := chi.URLParam(r, "slug")
	rest := "/" + chi.URLParam(r, "*")
	app, ok := h.installer.GetAppBySlug(slug)
	if !security.IsValidSlug(slug) || !ok || !app.Manifest.IsPackage() || app.Manifest.Package == nil ||
		!cleanPath(rest) {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	declared := app.Manifest.Package.ServesPublicly(rest)
	if !declared && isolationEnforced() {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	var wanted bool
	err := h.db.QueryRow(dbguard.OnPlatformPath(ctx),
		`SELECT wanted FROM platform.packages WHERE app_id = $1`, app.ID).Scan(&wanted)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpx.ServerError(w, r, err, "could not open the app")
		return
	}
	if !wanted {
		httpx.Error(w, http.StatusNotFound, "app not found")
		return
	}
	if !declared {
		h.installer.isolation.violation(rulePublicPath, app.ID)
	}
	h.forward(w, r, app.ID, "/public"+rest, "")
}

// cleanPath refuses a path that a server further on could read as another:
// a dot segment, an empty segment, a backslash — written out or escaped
// (%2e%2e, %5c), since a server further on may decode it.
func cleanPath(p string) bool {
	decoded, err := url.PathUnescape(p)
	if err != nil {
		return false
	}
	for _, q := range []string{p, decoded} {
		if strings.Contains(q, `\`) || q != "/" && path.Clean(q) != strings.TrimSuffix(q, "/") {
			return false
		}
	}
	return true
}

// packageDocumentCSP is laid over every document a package serves under
// apps.isolation = enforce. A sandbox without allow-same-origin gives the
// document an opaque origin: it runs, it posts its forms, and it reaches none
// of this origin's cookies, storage or pages. The platform's own policy (security.HeadersMiddleware) still applies
// beside it.
const packageDocumentCSP = "sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads"

// isDocument reports whether a response of this type can be opened as a page
// that runs script. No type at all counts, and so does one that says it is not
// known: a browser may sniff either into it. A stream of parts counts too: each
// has a type of its own.
func isDocument(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return true
	}
	switch media {
	case "text/html", "application/xhtml+xml", "image/svg+xml", "text/xml", "application/xml", "text/xsl",
		"multipart/x-mixed-replace", "unknown/unknown", "application/unknown", "*/*":
		return true
	}
	return strings.HasSuffix(media, "+xml")
}

// sandboxedByItself reports whether a package's response already carries a
// sandbox that gives the document an opaque origin: the package was built to
// run so, and warn has nothing to report about it.
func sandboxedByItself(header http.Header) bool {
	for _, policy := range header.Values("Content-Security-Policy") {
		for _, directive := range strings.Split(policy, ";") {
			tokens := strings.Fields(strings.ToLower(directive))
			if len(tokens) > 0 && tokens[0] == "sandbox" && !slices.Contains(tokens, "allow-same-origin") {
				return true
			}
		}
	}
	return false
}

// hasBody reports whether a response carries something a browser could open.
func hasBody(res *http.Response) bool {
	return res.ContentLength != 0 && res.StatusCode != http.StatusNoContent && res.StatusCode != http.StatusNotModified
}

// forward sends r to where the package runs, at path, without the session's
// cookies and with token (if any) as its only credential.
func (h *Handlers) forward(w http.ResponseWriter, r *http.Request, appID, path, token string) {
	ctx := r.Context()
	enforce := isolationEnforced()
	// ponytail: one read per request; cache on the bus with the gate if it shows.
	var endpoint string
	// Where a package runs is the deployment's, read on the platform path
	// after the caller has been let through.
	err := h.db.QueryRow(dbguard.OnPlatformPath(ctx),
		`SELECT endpoint FROM platform.packages WHERE app_id = $1 AND status = 'RUNNING' AND endpoint <> ''`,
		appID).Scan(&endpoint)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.Error(w, http.StatusServiceUnavailable, "the app is starting")
		return
	}
	if err != nil {
		slog.Error("packages: could not read where a package runs", "app_id", appID, "error", err)
		httpx.Error(w, http.StatusInternalServerError, "could not open the app")
		return
	}
	target, err := url.Parse(endpoint)
	if err != nil {
		// Not the error itself: url.Parse quotes the whole endpoint in it, and
		// an endpoint may carry a credential. The row is found by app_id.
		slog.ErrorContext(ctx, "packages: where a package runs is not a URL", "app_id", appID)
		httpx.Error(w, http.StatusInternalServerError, "could not open the app")
		return
	}

	// ponytail: 64 MB per request; a package that takes larger uploads says so in its manifest then.
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	proxy := &httputil.ReverseProxy{
		Transport: finalOnly{ctx},
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path, pr.Out.URL.RawPath = path, ""
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")
			if token != "" {
				pr.Out.Header.Set("Authorization", "Bearer "+token)
			}
			pr.SetXForwarded()
			// Who is asking, as this platform decided it (trusted proxies
			// only); what a package rate-limits on. The client's own copy
			// is never passed through.
			pr.Out.Header.Set("X-Real-IP", security.ClientIP(pr.In))
		},
		// The package answers on this origin, so it may not set this origin's
		// cookies: one named like the session would replace the person's.
		ModifyResponse: func(res *http.Response) error {
			res.Header.Del("Set-Cookie")
			res.Header.Del("Clear-Site-Data")
			// Nor widen where a service worker of this origin reaches, nor
			// — under enforce — open a page as this origin. Under warn a
			// document is served as before and reported, because a page
			// that reads storage or calls its own API without CORS stops
			// working in an opaque origin.
			res.Header.Del("Service-Worker-Allowed")
			// Nor say these a second time: they are the platform's
			// (security.HeadersMiddleware), and of two lines a browser may
			// follow the later. A second Content-Security-Policy only adds
			// to the first, so the package's own stays.
			for _, name := range []string{"Permissions-Policy", "X-Content-Type-Options", "X-Frame-Options", "Strict-Transport-Security"} {
				res.Header.Del(name)
			}
			// Two types are a page if either could be: which one counts is
			// the browser's choice.
			if types := res.Header.Values("Content-Type"); len(types) != 1 || isDocument(types[0]) {
				switch {
				case enforce:
					res.Header.Add("Content-Security-Policy", packageDocumentCSP)
				case hasBody(res) && !sandboxedByItself(res.Header):
					h.installer.isolation.violation(ruleDocument, appID)
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			slog.Warn("packages: the container did not answer", "app_id", appID, "error", err)
			httpx.Error(w, http.StatusBadGateway, "the app did not answer")
		},
	}
	proxy.ServeHTTP(w, r)
}

// packageTransport bounds a package that stops answering: it cannot hold the
// platform's connections open indefinitely.
//
// No keep-alive: a package's server that ends a body-less reply with a stray
// chunk terminator leaves "0" on the connection, and the next request on it
// failed as a malformed response — the app «could not load» at random.
// ponytail: a connection per request on the local Docker network; pool them
// again if a package's request rate makes the dials show.
var packageTransport = &http.Transport{
	Proxy:                 nil,
	DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
	ResponseHeaderTimeout: 60 * time.Second,
	DisableKeepAlives:     true,
}

// finalOnly hands the proxy a package's final response and nothing around it.
// ReverseProxy hears of a 1xx through the trace on the request's context,
// passes it on past ModifyResponse and clears the platform's own headers after
// it; and it passes on trailers, headers ModifyResponse never sees.
type finalOnly struct{ ctx context.Context }

func (f finalOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := packageTransport.RoundTrip(r.WithContext(f.ctx))
	if err != nil {
		return nil, err
	}
	// A copy: the body fills in the trailers of the response it came with.
	final := *res
	final.Trailer = nil
	return &final, nil
}
