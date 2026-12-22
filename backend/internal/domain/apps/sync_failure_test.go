/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package apps

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	appcatalog "github.com/gerege-systems/nexus-govstack/backend/internal/platform/catalog"
)

// The catalogue status is shown in /admin: a category and a status code,
// never the registry URL a transport error quotes or a database error's text.
func TestSyncFailureNeverShowsInternalText(t *testing.T) {
	const secret = "registry.internal.example"
	transport := &url.Error{Op: "Get", URL: "https://" + secret + "/catalog", Err: errors.New("connection refused")}
	cases := []struct {
		err  error
		want string
	}{
		{&appcatalog.StatusError{Code: 503, Status: "503 Service Unavailable"}, "the catalogue could not be fetched (HTTP 503)"},
		{fmt.Errorf("%w (generated_at x)", appcatalog.ErrStaleCatalog), appcatalog.ErrStaleCatalog.Error()},
		{fmt.Errorf("%w: %w", errCatalogNotSaved, errors.New(`relation "`+secret+`" does not exist`)), errCatalogNotSaved.Error()},
		{transport, "the app registry could not be reached"},
		{errors.New(secret + ": catalog signature does not verify"), "the catalogue could not be verified or accepted"},
	}
	for _, c := range cases {
		got := syncFailure(c.err)
		if got != c.want {
			t.Errorf("syncFailure(%v) = %q, want %q", c.err, got, c.want)
		}
		if strings.Contains(got, secret) {
			t.Errorf("syncFailure leaked internal text: %q", got)
		}
	}
}
