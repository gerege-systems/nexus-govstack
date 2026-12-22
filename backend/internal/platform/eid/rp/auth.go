/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"
)

// interaction is what the e-ID app shows the citizen while it asks them to
// approve. displayText60 is capped at sixty characters by the protocol.
type interaction struct {
	Type          string `json:"type"`
	DisplayText60 string `json:"displayText60,omitempty"`
}

// authInitiateBody is the ACSP_V2 initiate request.
//
// The challenge field is `rpChallenge` — authentication's, not signing's
// `digest`/`hashType`. Sending the wrong one leaves the server with an empty
// challenge, and the citizen's approval then fails inside the app with a
// message about processing rather than about anything they did.
//
// Interactions is the v3 form: the JSON list, base64-encoded by this platform.
// The CA hashes that string into the signed payload exactly as sent, so
// sending the string (rather than the list, which the CA would then serialise
// its own way) is what lets the signature be checked here byte for byte.
type authInitiateBody struct {
	RelyingPartyUUID  string `json:"relyingPartyUUID"`
	RelyingPartyName  string `json:"relyingPartyName"`
	CertificateLevel  string `json:"certificateLevel"`
	SignatureProtocol string `json:"signatureProtocol"`
	RPChallenge       string `json:"rpChallenge"`
	Interactions      string `json:"interactions"`
	// RPApp is the name the e-ID app shows on its approval screen.
	RPApp    string `json:"rp_app,omitempty"`
	RPAppURL string `json:"rp_app_url,omitempty"`
	// InitialCallbackURL is the same-device return address. Empty means
	// cross-device: the browser polls and e-ID sends the phone nowhere.
	InitialCallbackURL string `json:"initialCallbackUrl,omitempty"`
}

func (c *client) newAuthBody(displayText, callbackURL string) (authInitiateBody, *acspContext, error) {
	challenge, err := randomChallenge()
	if err != nil {
		return authInitiateBody{}, nil, err
	}
	text := strings.TrimSpace(displayText)
	if text == "" {
		text = c.rpName
	}
	// Sixty characters, counted in runes: the text is Mongolian, and cutting a
	// UTF-8 string by bytes ends it in half a letter.
	if runes := []rune(text); len(runes) > 60 {
		text = string(runes[:60])
	}
	list, err := json.Marshal([]interaction{{Type: "displayTextAndPIN", DisplayText60: text}})
	if err != nil {
		return authInitiateBody{}, nil, err
	}
	interactionsB64 := base64.StdEncoding.EncodeToString(list)
	body := authInitiateBody{
		RelyingPartyUUID:   c.rpUUID,
		RelyingPartyName:   c.rpName,
		CertificateLevel:   c.certLevel,
		SignatureProtocol:  "ACSP_V2",
		RPChallenge:        challenge,
		Interactions:       interactionsB64,
		RPApp:              c.rpName,
		InitialCallbackURL: callbackURL,
	}
	return body, &acspContext{
		RPChallenge: challenge, RelyingPartyName: c.rpName, InteractionsB64: interactionsB64,
		InitialCallbackURL: callbackURL, RequestedLevel: c.certLevel,
	}, nil
}

func (c *client) QRInitiate(ctx context.Context, displayText, callbackURL, _ string) (*StartResult, error) {
	body, sent, err := c.newAuthBody(displayText, callbackURL)
	if err != nil {
		return nil, fmt.Errorf("eid: build the challenge: %w", err)
	}
	v3 := c.linkMode == DeviceLinkV3
	if v3 && c.sealer == nil {
		return nil, errors.New("eid initiate: v3 device links need a sealer for the session secret")
	}
	callback := strings.TrimSpace(callbackURL) != ""
	// The flow types are the links this platform hands out. Legacy: one static
	// link serves the QR code and the same-device button, and the CA reports
	// App2App for a same-device open from a browser and an app alike. v3: the
	// QR code always, and with a callback the one same-device link issued.
	switch {
	case v3 && callback:
		sent.FlowTypes = []string{LinkQR, sameDeviceLinkType(callbackURL)}
	case v3 || !callback:
		sent.FlowTypes = []string{LinkQR}
	default:
		sent.FlowTypes = []string{LinkQR, LinkApp2App, LinkWeb2App}
	}
	raw, status, err := c.post(ctx, "/authentication/device-link/anonymous", body)
	if err != nil {
		return nil, err
	}
	receivedAt := time.Now()
	if err := checkInitiateStatus(raw, status); err != nil {
		return nil, err
	}
	var out struct {
		SessionID      string          `json:"sessionID"`
		SessionToken   string          `json:"sessionToken"`
		SessionSecret  string          `json:"sessionSecret"`
		DeviceLinkBase string          `json:"deviceLinkBase"`
		VC             json.RawMessage `json:"vc"`
	}
	// No snippet of the answer in this error, unlike the push start's: this
	// one carries sessionToken and sessionSecret, which never reach a log.
	if err := json.Unmarshal(raw, &out); err != nil || out.SessionID == "" {
		return nil, errors.New("eid initiate: no usable session id in the device-link answer")
	}
	vc := parseVerificationCode(out.VC)
	// What a v3 link is built from. Kept in legacy mode too, when the CA sent
	// it and it can be sealed, so the record is exercised before the switch.
	secret, keepErr := c.keepDeviceLink(sent, out.SessionToken, out.SessionSecret, out.DeviceLinkBase, receivedAt)
	if v3 && keepErr != nil {
		return nil, fmt.Errorf("eid initiate: v3 device link: %w", keepErr)
	}
	if !v3 && keepErr != nil && c.sealer != nil {
		// Not fatal while links are legacy, but it would be the day v3 is
		// switched on, so it is said now.
		slog.Warn("eid: the v3 device-link fields could not be kept; EID_DEVICE_LINK_MODE=v3 would fail", "reason", keepErr.Error())
	}
	sent.DeviceLinkV3 = v3
	if err := c.remember(ctx, out.SessionID, sent); err != nil {
		return nil, fmt.Errorf("eid initiate: record what was sent: %w", err)
	}
	if !v3 {
		link := SameDeviceLink(out.DeviceLinkBase, out.SessionID, vc)
		return &StartResult{SessionID: out.SessionID, VerificationCode: vc, DeviceLinkURL: link, DeviceLink: link}, nil
	}
	started := &StartResult{SessionID: out.SessionID, VerificationCode: vc, QRRefresh: true}
	if started.DeviceLinkURL, err = BuildDeviceLink(c.linkInput(sent, secret, LinkQR, 0)); err != nil {
		return nil, fmt.Errorf("eid initiate: %w", err)
	}
	// The same-device link exists only with a callback: the CA refuses a
	// Web2App/App2App open of a session that has nowhere to return to.
	if callback {
		if started.DeviceLink, err = BuildDeviceLink(c.linkInput(sent, secret, sameDeviceLinkType(callbackURL), 0)); err != nil {
			return nil, fmt.Errorf("eid initiate: %w", err)
		}
	}
	return started, nil
}

// keepDeviceLink checks the CA's device-link fields and records them on sent,
// the secret sealed. It returns the plain secret for the links drawn now.
func (c *client) keepDeviceLink(sent *acspContext, token, secret, base string, receivedAt time.Time) ([]byte, error) {
	if c.sealer == nil {
		return nil, errors.New("no sealer for the session secret")
	}
	if !deviceLinkTokenPattern.MatchString(token) {
		return nil, errors.New("the answer carries no usable sessionToken")
	}
	key, err := decodeSessionSecret(secret)
	if err != nil {
		return nil, err
	}
	validBase, ok := validDeviceLinkBase(base)
	if !ok {
		return nil, errors.New("the answer carries no usable deviceLinkBase")
	}
	sealed, err := c.sealer.Seal(key)
	if err != nil {
		return nil, fmt.Errorf("seal the session secret: %w", err)
	}
	sent.SessionToken, sent.SessionSecretSealed = token, sealed
	sent.DeviceLinkBase, sent.ReceivedAt = validBase, receivedAt
	return key, nil
}

// linkInput is the device link of an authentication session.
func (c *client) linkInput(sent *acspContext, secret []byte, linkType string, elapsed int) DeviceLinkInput {
	scheme := acspSchemeNameDefault
	if c.v != nil && c.v.schemeName != "" {
		scheme = c.v.schemeName
	}
	return DeviceLinkInput{
		Base: sent.DeviceLinkBase, Type: linkType, Elapsed: elapsed,
		SessionToken: sent.SessionToken, SessionType: "auth", Lang: deviceLinkLang,
		SchemeName: scheme, SignatureProtocol: "ACSP_V2", Challenge: sent.RPChallenge,
		RelyingPartyName: sent.RelyingPartyName, InteractionsB64: sent.InteractionsB64,
		InitialCallbackURL: sent.InitialCallbackURL, Secret: secret,
	}
}

func (c *client) QRLink(ctx context.Context, sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", ErrNoDeviceLink
	}
	sent, err := c.sent(ctx, sessionID)
	if err != nil {
		return "", fmt.Errorf("eid: read what was sent: %w", err)
	}
	if sent == nil || !sent.DeviceLinkV3 || len(sent.SessionSecretSealed) == 0 || c.sealer == nil {
		return "", ErrNoDeviceLink
	}
	secret, err := c.sealer.Open(sent.SessionSecretSealed)
	if err != nil {
		return "", fmt.Errorf("eid: open the session secret: %w", err)
	}
	// floor(now − receivedAt), by this platform's own clock: the CA sends no
	// time and needs none.
	elapsed := int(time.Since(sent.ReceivedAt) / time.Second)
	if elapsed < 0 {
		elapsed = 0
	}
	return BuildDeviceLink(c.linkInput(sent, secret, LinkQR, elapsed))
}

// defaultDeviceLinkBase is the CA's /dl page, used when the initiate answer
// names none (or names one this platform will not send a citizen to).
const defaultDeviceLinkBase = "https://ca.eidmongolia.mn/dl"

// SameDeviceLink is the one device link: `{deviceLinkBase}?sessionId=…&vc=…`.
// A relying party opens it when the citizen is on the phone that holds the e-ID
// app — from a mobile browser (Web2App) and from a native app (App2App) alike —
// and draws it as the QR code otherwise.
//
// It is an https link, not the app's own `eidmongolia://` scheme. On a phone
// with the app the link opens the app directly (a Universal Link / App Link);
// without it, or where the OS declines to hand the link over, it lands on the
// CA's /dl page, which tries the scheme itself and otherwise offers the stores.
// Opening the scheme from here skips all of that and, with no app installed,
// fails without a word.
//
// As a QR code the same link serves both scanners. A phone's own camera opens
// it like any link and lands in the app the same way; the e-ID app's scanner
// finds the id after `sessionId=` and the code after `&vc=` wherever they sit
// in the string (2.2.1, iOS and Android), as it did in the bare
// `sessionId=…&vc=…` this replaced — which is why sessionId is written first
// and the code straight after it. The code rides along so the phone draws the
// consent screen the moment the scan lands, before its attested GET of the
// session returns. That GET still decides: the app compares the two and drops
// the request if they differ, and the server checks the code the citizen
// confirmed at approval.
//
// The base is the CA's to name, but only an absolute https URL is taken from
// it: anything else in that field would send the citizen somewhere this
// platform cannot vouch for, so it falls back to the CA's own page.
func SameDeviceLink(base, sessionID, vc string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		u, _ = url.Parse(defaultDeviceLinkBase)
	}
	query := "sessionId=" + url.QueryEscape(sessionID)
	if vc != "" {
		query += "&vc=" + url.QueryEscape(vc)
	}
	rest := u.Query()
	rest.Del("sessionId")
	rest.Del("vc")
	if len(rest) > 0 {
		query += "&" + rest.Encode()
	}
	u.RawQuery = query
	u.Fragment = ""
	return u.String()
}

func (c *client) Initiate(ctx context.Context, nationalID, displayText, callbackURL string) (*StartResult, error) {
	body, sent, err := c.newAuthBody(displayText, callbackURL)
	if err != nil {
		return nil, fmt.Errorf("eid: build the challenge: %w", err)
	}
	sent.FlowTypes = []string{"Notification"}
	// The semantics identifier is ETSI EN 319 412-1's for a natural person:
	// PNOMN-<civil id>.
	path := "/authentication/notification/etsi/PNOMN-" + url.PathEscape(strings.TrimSpace(nationalID))
	raw, status, err := c.post(ctx, path, body)
	if err != nil {
		return nil, err
	}
	if err := checkInitiateStatus(raw, status); err != nil {
		return nil, err
	}
	var out struct {
		SessionID string          `json:"sessionID"`
		VC        json.RawMessage `json:"vc"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.SessionID == "" {
		return nil, fmt.Errorf("eid initiate: no session id in the answer: %s", snippet(raw))
	}
	if err := c.remember(ctx, out.SessionID, sent); err != nil {
		return nil, fmt.Errorf("eid initiate: record what was sent: %w", err)
	}
	return &StartResult{SessionID: out.SessionID, VerificationCode: parseVerificationCode(out.VC)}, nil
}
