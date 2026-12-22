/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	stdcrypto "crypto"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

// ACSP_V2 (Authentication Context Signature Protocol v2) is what the citizen's
// phone actually signs when they approve a sign-in. It is Smart-ID RP-API v3's
// payload, byte for byte (https://sk-eid.github.io/smart-id-documentation/rp-api/signature_protocols.html):
//
//	message := schemeName '|' 'ACSP_V2' '|' serverRandom '|' rpChallenge '|' userChallenge '|'
//	           B64(relyingPartyName) '|' B64(brokeredRpName) '|' B64(SHA-256(interactions)) '|'
//	           interactionTypeUsed '|' initialCallbackUrl '|' flowType
//	digest  := HASH_hashAlgorithm(UTF8(message))
//
// This is a verbatim copy of the CA's own builder (ca-eidmongolia-mn
// server/internal/crypto/acsp.go); the CA, its TypeScript SDK, the phone SDKs
// and this file all assemble the same string, and a single byte of difference
// means the signature does not verify. Base64 values (serverRandom,
// rpChallenge, interactions) go in as the text they are, never decoded;
// userChallenge is base64url. The values the relying party sent — its name,
// its interactions string, its callback URL — go in exactly as sent.

// acspSchemeNameDefault is what the CA publishes as capabilities.acsp_scheme_name
// unless it was reconfigured; Smart-ID client libraries expect this value.
const acspSchemeNameDefault = "smart-id"

// acspParams are the inputs of the payload, all strings, base64s as text.
type acspParams struct {
	SchemeName          string // "smart-id"
	ServerRandom        string // base64 std, from the response
	RPChallenge         string // base64 std, the one this platform sent
	UserChallenge       string // base64url, 43 characters, from the response
	RelyingPartyName    string // the RAW name this platform sent (base64 applied here)
	BrokeredRpName      string // "" — this platform brokers for nobody
	InteractionsB64     string // the base64 string this platform sent, unchanged
	InteractionTypeUsed string // from the response
	InitialCallbackURL  string // the RAW callback URL this platform sent ("" when none)
	FlowType            string // QR | App2App | Web2App | Notification, from the response
}

// acspPayload is the UTF-8 message the signature covers.
func acspPayload(p acspParams) []byte {
	b64 := func(s string) string {
		if s == "" {
			return ""
		}
		return base64.StdEncoding.EncodeToString([]byte(s))
	}
	ih := sha256.Sum256([]byte(p.InteractionsB64))
	return []byte(strings.Join([]string{
		p.SchemeName, "ACSP_V2", p.ServerRandom, p.RPChallenge, p.UserChallenge,
		b64(p.RelyingPartyName), b64(p.BrokeredRpName),
		base64.StdEncoding.EncodeToString(ih[:]),
		p.InteractionTypeUsed, p.InitialCallbackURL, p.FlowType,
	}, "|"))
}

// acspDigest is HASH(payload) for the session's hash algorithm.
func acspDigest(h stdcrypto.Hash, p acspParams) []byte {
	d := h.New()
	d.Write(acspPayload(p))
	return d.Sum(nil)
}
