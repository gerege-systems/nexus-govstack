/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

import (
	"net/http"
	"time"
)

// UseMCPHTTP lets a test reach its own TLS server, which the guarded client
// rightly refuses; it answers the undo.
func UseMCPHTTP(c *http.Client) func() {
	before := mcpHTTP
	mcpHTTP = c
	return func() { mcpHTTP = before }
}

// NewConnectorState is a sign-in state as startOAuth issues one, stamped with
// the given moment — so a test can keep one that is already too old.
func NewConnectorState(issued time.Time) string { return newState(issued) }

// UseCatalogURL points a catalogue connector at a test server; it answers the undo.
func UseCatalogURL(key, address string) func() {
	for i := range connectorCatalog {
		if connectorCatalog[i].Key == key {
			before := connectorCatalog[i].URL
			connectorCatalog[i].URL = address
			return func() { connectorCatalog[i].URL = before }
		}
	}
	return func() {}
}
