/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

// ListPage is the envelope a new list endpoint answers with.
//
// The platform's existing lists grew one shape each — {"people": [...],
// "total": n}, {"devices": [...]}, a bare array — and those stay as they are,
// because the shell and every distribution read them. A new endpoint uses this
// one, so a client learns a single way to page:
//
//	{"items": [...], "next_cursor": "opaque"}
//
// NextCursor is opaque to the client and empty on the last page; the client
// sends it back unchanged as ?cursor=. A cursor rather than an offset: an offset
// re-reads every skipped row and shifts when a row is inserted ahead of it.
//
// Items is never nil when encoded by a handler that builds it with make, so an
// empty page is [] rather than null.
type ListPage[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}
