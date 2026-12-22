/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

// sessionResponse is e-ID's session answer.
//
// The person block is the reason this package exists in this repository. Its
// field names are e-ID's own and line up with core.gerege.mn's register, which
// is what keeps the three names from being confused: firstName is the name,
// lastName is the patronymic, familyName is the clan name.
type sessionResponse struct {
	State  string `json:"state"`
	Result *struct {
		EndResult      string `json:"endResult"`
		DocumentNumber string `json:"documentNumber"`
	} `json:"result"`
	Cert *struct {
		Value            string `json:"value"` // base64 DER
		CertificateLevel string `json:"certificateLevel"`
	} `json:"cert"`
	// The signed part (v3): the protocol, the phone's signature over the
	// ACSP_V2 payload with the randoms that went into it, and which of the
	// offered interactions the citizen saw. verify.go reads these.
	SignatureProtocol   string          `json:"signatureProtocol"`
	InteractionTypeUsed string          `json:"interactionTypeUsed"`
	Signature           *signatureBlock `json:"signature"`
	User                *struct {
		FirstName   string `json:"firstName"`
		LastName    string `json:"lastName"`
		FamilyName  string `json:"familyName"`
		FirstNameEn string `json:"firstNameEn"`
		LastNameEn  string `json:"lastNameEn"`
		CivilID     string `json:"civilId"`
		RegNo       string `json:"regNo"`
		BirthDate   string `json:"birthDate"`
		Gender      string `json:"gender"`
		GeID        int64  `json:"geID"`
		// The citizenship, ISO 3166-1 alpha-3. Either name is read: e-ID has not said which it sends.
		Nationality string `json:"nationality"`
		Citizenship string `json:"citizenship"`
		// The names e-ID used before it aligned them with the register. Read as
		// a fallback so that a deployment pointed at an older e-ID keeps working
		// through the change rather than losing every citizen's name on the day
		// one side is upgraded and the other is not.
		GivenName string `json:"givenName"`
		Surname   string `json:"surname"`
	} `json:"person"`
}

func (c *client) Session(ctx context.Context, sessionID string, timeoutMs int) (*SessionResult, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("eid: empty session id")
	}
	path := fmt.Sprintf("/session/%s?timeoutMs=%d", url.PathEscape(sessionID), timeoutMs)
	raw, status, err := c.get(ctx, path)
	if err != nil {
		return nil, err
	}
	// e-ID keeps a session only while it lives: once it has ended and been read,
	// or its deadline has passed, the id is gone and every further poll is a
	// 404. That is the session's answer, not a failure of this platform — as a
	// failure it reached the citizen as a 502 on the sign-in card, one per
	// check, until the screen gave up on a session that was merely over.
	if status == http.StatusNotFound {
		return &SessionResult{State: StateExpired}, nil
	}
	if status >= 300 {
		return nil, fmt.Errorf("eid session: status %d: %s", status, snippet(raw))
	}

	var out sessionResponse
	if err := json.Unmarshal(raw, &out); err != nil || out.State == "" {
		return nil, fmt.Errorf("eid session: invalid answer: %s", snippet(raw))
	}
	if out.State != "COMPLETE" {
		return &SessionResult{State: StateRunning}, nil
	}

	// COMPLETE says the session ended, not that it succeeded.
	endResult := ""
	if out.Result != nil {
		endResult = out.Result.EndResult
	}
	if endResult != "OK" {
		if endResult == "TIMEOUT" {
			return &SessionResult{State: StateExpired}, nil
		}
		// USER_REFUSED*, WRONG_VC, DOCUMENT_UNUSABLE and the rest: the citizen
		// did not approve this.
		return &SessionResult{State: StateRefused}, nil
	}
	if out.User == nil {
		return nil, fmt.Errorf("eid session: approved with no person block: %s", snippet(raw))
	}

	// OK is a claim; this is where it is checked (verify.go).
	verified := false
	if c.mode != VerifyOff {
		sent, serr := c.sent(ctx, sessionID)
		if serr != nil {
			return nil, fmt.Errorf("eid session %s: read what was sent: %w", sessionID, serr)
		}
		got := &signedSession{
			SignatureProtocol: out.SignatureProtocol, InteractionTypeUsed: out.InteractionTypeUsed,
			Signature: out.Signature, UserCivilID: out.User.CivilID,
		}
		if out.Cert != nil {
			got.CertValue, got.CertLevel = out.Cert.Value, out.Cert.CertificateLevel
		}
		leaf, issuer, err := c.v.verify(sent, got)
		if err == nil {
			err = c.v.checkRevocation(ctx, leaf, issuer)
		}
		if err != nil {
			if c.mode == VerifyEnforce {
				return nil, fmt.Errorf("eid session %s: %w", sessionID, err)
			}
			slog.Warn("eid: approved session did not verify; admitted because EID_VERIFY_RESPONSE=warn",
				"session", sessionID, "reason", err.Error())
		} else {
			verified = true
		}
	}

	id := &Identity{
		CivilID:     out.User.CivilID,
		NationalID:  out.User.RegNo,
		FirstName:   firstNonEmpty(out.User.FirstName, out.User.GivenName),
		LastName:    firstNonEmpty(out.User.LastName, out.User.Surname),
		FamilyName:  out.User.FamilyName,
		FirstNameEn: out.User.FirstNameEn,
		LastNameEn:  out.User.LastNameEn,
		BirthDate:   out.User.BirthDate,
		Gender:      out.User.Gender,
		GeID:        out.User.GeID,
		Nationality: strings.ToUpper(strings.TrimSpace(firstNonEmpty(out.User.Nationality, out.User.Citizenship))),
	}
	if out.Cert != nil {
		id.KYCLevel = out.Cert.CertificateLevel
		// A certificate that cannot be parsed is skipped rather than fatal: it
		// is additional information, and the citizen has already approved.
		id.Certificate = parseCertificate(out.Cert.Value)
	}
	if out.Result != nil {
		id.DocumentNumber = out.Result.DocumentNumber
	}
	if out.Signature != nil {
		id.UserChallenge = out.Signature.UserChallenge
	}
	id.Verified = verified
	return &SessionResult{State: StateComplete, Identity: id}, nil
}
