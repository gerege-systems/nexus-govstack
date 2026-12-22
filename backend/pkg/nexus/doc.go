/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Third-party types in the contract.
 *
 * Two libraries are part of this package's API, not an implementation detail
 * behind it:
 *
 *	github.com/go-chi/chi/v5   Module.RegisterRoutes
 *	                           and IdentityRail.Mount take a chi.Router.
 *	github.com/jackc/pgx/v5    DB returns pgx.Rows, pgx.Row and pgx.Tx and takes
 *	                           pgx.TxOptions.
 *
 * A distribution compiles against those types, so a major version of either
 * (chi v6, pgx v6) is a major version of this package, and a minor upgrade that
 * changes a method set on those interfaces is a breaking change here too. They
 * are not wrapped: a wrapper would be a second router and a second driver API to
 * learn, for the sake of a swap nobody has asked for.
 *
 * # Recording an API change
 *
 * testdata/api.txt is the exported surface (api_golden_test.go). Every version
 * of that file must have a line in testdata/api_changes.txt:
 *
 *	<sha256 of api.txt>  <what changed, and what a caller has to do>
 *
 * `go test ./pkg/nexus -update` rewrites api.txt and appends a line with the new
 * hash and a TODO; the test fails until the TODO is replaced with a sentence.
 * The file is the changelog a distribution maintainer reads before bumping.
 *
 * # Lists
 *
 * New list endpoints answer with ListPage (see listpage.go). Existing endpoints
 * keep the shapes they have: the shell and every distribution read them.
 *
 * PlatformVersion (internal/platform/config) is the semver a release build stamps
 * with -ldflags; an unstamped build reports the default written there.
 */

package nexus
