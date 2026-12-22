/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/httpx"
)

//go:embed migrations/*.sql
var migrations embed.FS

func tls13() *tls.Config { return &tls.Config{MinVersion: tls.VersionTLS13} }

// Answer writes value as JSON.
func Answer(w http.ResponseWriter, status int, value any) { httpx.JSON(w, status, value) }

// Fail answers {"error": message, "code": code}. code is stable, for the
// caller's program; message is for the person who reads its log.
func Fail(w http.ResponseWriter, status int, code, message string) {
	httpx.ErrorCode(w, status, code, message)
}

// Broken logs err and answers 500 without saying what it was.
func Broken(w http.ResponseWriter, r *http.Request, err error) {
	httpx.LogFailure(r, "the block failed", err)
	Fail(w, http.StatusInternalServerError, "INTERNAL", "something went wrong")
}

// Read decodes the request's JSON body into dst. A body that is empty, broken,
// followed by something else, or has a field dst does not know is answered
// 400, and Read reports false.
func Read(w http.ResponseWriter, r *http.Request, dst any) bool {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	err := d.Decode(dst)
	if err == nil {
		if _, more := d.Token(); !errors.Is(more, io.EOF) {
			err = errors.New("more than one JSON value")
		}
	}
	if err == nil {
		return true
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		Fail(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "the body is too large")
		return false
	}
	Fail(w, http.StatusBadRequest, "INVALID_BODY", "the body is not the JSON this address takes")
	return false
}

// TLSConfig is how a block calls another system over TLS without net/http, a
// mail relay for example: with the same oldest version as its HTTP calls.
func TLSConfig(serverName string) *tls.Config {
	return &tls.Config{ServerName: serverName, MinVersion: http.DefaultTransport.(*http.Transport).TLSClientConfig.MinVersion}
}
