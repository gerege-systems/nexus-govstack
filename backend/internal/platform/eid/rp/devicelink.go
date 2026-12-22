/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Dynamic device links (Smart-ID RP-API v3), as the CA specifies them in
// ca-eidmongolia-mn docs/DEVICE_LINK_V3.md.
//
// The static `{deviceLinkBase}?sessionId=…&vc=…` link (SameDeviceLink) was the
// same string in the QR code and behind the "open the app" button, and it lived
// as long as the session did. The phone could not tell a scan from a tap, and a
// link forwarded over SMS signed in whoever opened it. A v3 link carries its
// own type and an authCode — HMAC-SHA256 under the session's sessionSecret,
// which only this backend holds — and the QR form carries elapsedSeconds, so
// the code on the screen is redrawn every second and a copy of it is stale
// within the CA's window. The CA recomputes the authCode and binds the session
// to the link type it was opened with; that type is the flowType the approval
// is signed with.
//
// Since 2026-10-02 the CA opens a device-link session only through a v3 link:
// the static link answers DEVICE_LINK_REQUIRED in the citizen's app and the
// session runs out as TIMEOUT (developer.eidmongolia.mn §4.2). v3 is therefore
// the default; legacy stays selectable only for a CA that still serves it.

// DeviceLinkMode is which kind of device link a session is handed out with.
type DeviceLinkMode string

const (
	// DeviceLinkLegacy is the static `?sessionId=&vc=` link every e-ID app reads.
	DeviceLinkLegacy DeviceLinkMode = "legacy"
	// DeviceLinkV3 is the dynamic, authCode-protected link (build 59 onwards).
	DeviceLinkV3 DeviceLinkMode = "v3"
)

// ParseDeviceLinkMode reads EID_DEVICE_LINK_MODE. Unset, and anything it does
// not know, is v3 — the only link the CA still opens.
func ParseDeviceLinkMode(raw string) (DeviceLinkMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "v3":
		return DeviceLinkV3, true
	case "legacy":
		return DeviceLinkLegacy, true
	}
	return DeviceLinkV3, false
}

// The link types (the CA's flowType for an approval opened through one).
const (
	LinkQR      = "QR"
	LinkWeb2App = "Web2App"
	LinkApp2App = "App2App"
)

// deviceLinkVersion is the only version the protocol has.
const deviceLinkVersion = "1.0"

// deviceLinkLang is the language of the CA's /dl fallback page (ISO 639-2).
const deviceLinkLang = "mon"

// DeviceLinkInput is everything a link is built from: the session's values as
// the CA returned them, and the request's values exactly as this platform sent
// them (the CA hashes the strings, not their meaning).
type DeviceLinkInput struct {
	Base         string // deviceLinkBase, verbatim
	Type         string // QR | Web2App | App2App
	Elapsed      int    // QR only: whole seconds since the start answer arrived
	SessionToken string
	SessionType  string // auth | sign | cert
	Lang         string // three lower-case letters

	SchemeName        string // the CA's acsp_scheme_name, "smart-id"
	SignatureProtocol string // ACSP_V2 | RAW_DIGEST_SIGNATURE | "" (cert)
	// Challenge is rpChallenge (auth) or digest (sign), as base64 text.
	Challenge        string
	RelyingPartyName string
	BrokeredRPName   string
	// InteractionsB64 is the base64 interactions string as sent.
	InteractionsB64 string
	// InitialCallbackURL is the raw callback for Web2App/App2App; a QR link
	// hashes an empty one whatever the session was started with.
	InitialCallbackURL string
	// Secret is BASE64-DECODE(sessionSecret).
	Secret []byte
}

var (
	deviceLinkTokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	deviceLinkLangPattern  = regexp.MustCompile(`^[a-z]{3}$`)
)

// ErrDeviceLinkInput is a link that could not be built from what it was given.
var ErrDeviceLinkInput = errors.New("eid: device link input unusable")

// BuildDeviceLink returns the protected link:
//
//	{base}?deviceLinkType=T[&elapsedSeconds=E]&sessionToken=S&sessionType=X&version=1.0&lang=L&authCode=A
//
// with no URL encoding (every value is URL-safe) and the parameters in exactly
// this order — the CA compares the string byte for byte.
func BuildDeviceLink(in DeviceLinkInput) (string, error) {
	switch {
	case in.Base == "" || strings.ContainsAny(in.Base, "?#% "):
		return "", fmt.Errorf("%w: base", ErrDeviceLinkInput)
	case in.Type != LinkQR && in.Type != LinkWeb2App && in.Type != LinkApp2App:
		return "", fmt.Errorf("%w: type %q", ErrDeviceLinkInput, in.Type)
	case in.Type == LinkQR && in.Elapsed < 0:
		return "", fmt.Errorf("%w: negative elapsedSeconds", ErrDeviceLinkInput)
	case !deviceLinkTokenPattern.MatchString(in.SessionToken):
		return "", fmt.Errorf("%w: sessionToken", ErrDeviceLinkInput)
	case in.SessionType != "auth" && in.SessionType != "sign" && in.SessionType != "cert":
		return "", fmt.Errorf("%w: sessionType %q", ErrDeviceLinkInput, in.SessionType)
	case !deviceLinkLangPattern.MatchString(in.Lang):
		return "", fmt.Errorf("%w: lang", ErrDeviceLinkInput)
	case len(in.Secret) == 0:
		return "", fmt.Errorf("%w: no session secret", ErrDeviceLinkInput)
	}
	var b strings.Builder
	b.WriteString(in.Base)
	b.WriteString("?deviceLinkType=")
	b.WriteString(in.Type)
	if in.Type == LinkQR {
		b.WriteString("&elapsedSeconds=")
		b.WriteString(strconv.Itoa(in.Elapsed))
	}
	b.WriteString("&sessionToken=")
	b.WriteString(in.SessionToken)
	b.WriteString("&sessionType=")
	b.WriteString(in.SessionType)
	b.WriteString("&version=" + deviceLinkVersion)
	b.WriteString("&lang=")
	b.WriteString(in.Lang)
	unprotected := b.String()

	callback := in.InitialCallbackURL
	if in.Type == LinkQR {
		callback = ""
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	payload := strings.Join([]string{
		in.SchemeName, in.SignatureProtocol, in.Challenge,
		b64(in.RelyingPartyName), b64(in.BrokeredRPName), in.InteractionsB64,
		callback, unprotected,
	}, "|")
	mac := hmac.New(sha256.New, in.Secret)
	mac.Write([]byte(payload))
	return unprotected + "&authCode=" + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// decodeSessionSecret is BASE64-DECODE(sessionSecret). The CA sends standard
// base64; sessions it started before 2026-09-30 carried base64url, which it
// still accepts, and so does this.
func decodeSessionSecret(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) > 0 {
		return b, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) == 0 {
		return nil, errors.New("sessionSecret is not base64")
	}
	return b, nil
}

// validDeviceLinkBase takes the CA's deviceLinkBase only as an absolute https
// URL with nothing after the path: the CA checks that an opened link starts
// with its own base, and anything else would send the citizen somewhere this
// platform cannot vouch for.
func validDeviceLinkBase(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(raw, "?#% ") {
		return "", false
	}
	return raw, true
}

// sameDeviceLinkType is the link a callback-carrying session is opened with on
// the citizen's own phone: Web2App when the callback is a web page (a mobile
// browser), App2App when it is a native app's own scheme (EID_APP_CALLBACKS).
func sameDeviceLinkType(callbackURL string) string {
	if u, err := url.Parse(strings.TrimSpace(callbackURL)); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		return LinkWeb2App
	}
	return LinkApp2App
}
