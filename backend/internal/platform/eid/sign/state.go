/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
)

// signState is what is kept between the calls of one ceremony.
type signState struct {
	RegNo        string `json:"reg_no"`
	FullName     string `json:"full_name"`
	Filename     string `json:"filename"`
	PDFBase64    string `json:"pdf_b64"`
	DocHashB64   string `json:"doc_hash_b64"`
	V3SessionID  string `json:"v3_session_id"`
	State        string `json:"state"` // running | completed | failed | expired | rejected
	SignerName   string `json:"signer_name"`
	SignerSerial string `json:"signer_serial"`
	CompletedAt  string `json:"completed_at"`
	// OnBehalfOfOrg is the organisation's ETSI id; empty for a personal signature.
	OnBehalfOfOrg string `json:"on_behalf_of_org"`
	// OnBehalfOfOrgName is the name e-ID *confirmed* when polling — not the one
	// the client sent, which is not evidence of anything.
	OnBehalfOfOrgName string `json:"on_behalf_of_org_name"`
	// Signature and SignerCert are the evidence the completion rests on: the
	// CA's signature object and the certificate (base64 DER) that verified
	// against this ceremony's digest.
	Signature  json.RawMessage `json:"signature,omitempty"`
	SignerCert string          `json:"signer_cert,omitempty"`

	// The PDF ceremony (pades.go) runs two e-ID sessions under this one id;
	// a digest ceremony leaves these empty.
	//
	// Stage is stageCert while the citizen's phone is asked which signing
	// certificate to use, then stageSign while it is asked for PIN2 over the
	// prepared document's DTBS (which DocHashB64 then holds).
	Stage string `json:"stage,omitempty"`
	// ExpiresAt is when e-ID gives up on the current session, as e-ID said.
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	// ClaimedRole is the role e-ID computed for the organisation, carried
	// unchanged into the signature (pades.PrepareOptions.ClaimedRole).
	ClaimedRole string `json:"claimed_role,omitempty"`
	// DTBSB64 is what the PIN2 session signs: the prepared document's
	// signed attributes, hashed. DocHashB64 stays the document's own hash.
	DTBSB64 string `json:"dtbs_b64,omitempty"`
	// Prepared is pades.Prepare's opaque state: the prepared document, which
	// is why PDFBase64 is dropped once it is set (the row is capped at 16 MiB).
	Prepared []byte `json:"prepared,omitempty"`
	// SignedPDFBase64 is the finished PAdES-BASELINE-LT document, and
	// Prepared is dropped once it is set. Registration is e-ID's record of it
	// (/verify), kept until e-ID has accepted it.
	SignedPDFBase64 string          `json:"signed_pdf_b64,omitempty"`
	Registration    json.RawMessage `json:"registration,omitempty"`
	// Appearance is where the signer put the visible signature on the page;
	// nil is an invisible one (pades.PrepareOptions.Appearance).
	Appearance      *pades.Appearance `json:"appearance,omitempty"`
	VerifyPageFirst bool              `json:"verify_page_first,omitempty"`
	AutoStamp       bool              `json:"auto_stamp,omitempty"`
	// VerifyURL is e-ID's page for the signed document, from its registration.
	VerifyURL string `json:"verify_url,omitempty"`
	// CallbackURL is where e-ID's app returns a phone's browser (Web2App);
	// DeviceLink is the link that browser opens instead of a push.
	CallbackURL string `json:"callback_url,omitempty"`
	DeviceLink  string `json:"device_link,omitempty"`
}

// The stages of a PDF ceremony.
const (
	stageCert = "cert"
	stageSign = "sign"
)

const (
	statePrefix = "pdfsign:"
	// maxPDFBytes is the largest document e-ID's PAdES profile signs
	// (pades.MaxInputBytes, discovery's pdfSigning.clientSide.maxInputBytes).
	// A larger one could never be prepared, so it is refused before the
	// citizen's phone is asked anything.
	maxPDFBytes = pades.MaxInputBytes
	// signCertLevel is the certificate level a signature asks for and is
	// verified against. QUALIFIED, unlike sign-in's ADVANCED: accepting
	// ADVANCED here would quietly produce something that is not a qualified
	// signature.
	signCertLevel = "QUALIFIED"
	// maxJSONAnswer bounds a JSON reply from e-ID. The largest carries one
	// certificate; a megabyte is generous and still not a way to make this
	// process allocate whatever the far end sends.
	maxJSONAnswer = 1 << 20
)

func (u *usecase) saveState(ctx context.Context, id string, st signState) error {
	encoded, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("eidsign: encode the session: %w", err)
	}
	return u.cache.Set(ctx, statePrefix+id, string(encoded), stateTTL(st))
}

// stateTTL is how long a ceremony in this state is kept. A completed one holds
// a signature the citizen has already given, so it outlives StampWindow. A
// running one is kept for as long as e-ID said its session lives, and
// runningStateTTL past that: e-ID's own TIMEOUT is what ends a wait, not a
// window chosen here.
func stateTTL(st signState) time.Duration {
	if st.State == "completed" {
		return signedStateTTL
	}
	return runningStateTTL + max(time.Until(st.ExpiresAt), 0)
}

func (u *usecase) loadState(ctx context.Context, id string) (signState, error) {
	var st signState
	raw, err := u.cache.Get(ctx, statePrefix+id)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return st, err
	}
	return st, nil
}
