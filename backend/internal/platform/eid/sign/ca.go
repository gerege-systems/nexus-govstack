/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package sign

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	eidrp "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
)

func randID() string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("%x", buf)
}

// setRPAuth presents the relying party's secret, when there is one.
func (u *usecase) setRPAuth(req *http.Request) {
	if u.cfg.APISecret != "" {
		req.Header.Set("Authorization", "Bearer "+u.cfg.APISecret)
	}
}

// startV3Sign opens the signature session and pushes PIN2 to the citizen.
func (u *usecase) startV3Sign(ctx context.Context, etsi, digestB64, displayName, onBehalfOfOrg, displayText, fileName string) (sessionID, code string, err error) {
	_ = displayName // e-ID takes the name from the certificate, not from us
	body := map[string]any{
		"relyingPartyUUID": u.cfg.RPUUID,
		"relyingPartyName": u.cfg.RPName,
		"certificateLevel": signCertLevel,
		// RAW_DIGEST_SIGNATURE: the phone signs the digest itself. ACSP_V2 is
		// sign-in's protocol; the CA still accepts it here for old clients, but
		// the documented signing contract (RP_INTEGRATION.md) is this one.
		"signatureProtocol": "RAW_DIGEST_SIGNATURE",
		"digest":            digestB64,
		"hashType":          "SHA256",
		"interactions": []map[string]string{
			{"type": "displayTextAndPIN", "displayText60": clampDisplayText(displayText)},
		},
	}
	if onBehalfOfOrg != "" {
		body["onBehalfOf"] = onBehalfOfOrg
	}
	// The document's name, for the public verification page. Omitted when
	// empty, which leaves e-ID to guess it from the interaction text.
	if name := clampFileName(fileName); name != "" {
		body["fileName"] = name
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return "", "", fmt.Errorf("eidsign: encode the request: %w", err)
	}
	endpoint := strings.TrimRight(u.cfg.BaseURL, "/") + "/signature/notification/etsi/" + url.PathEscape(etsi)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	u.setRPAuth(req)

	resp, err := u.client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = resp.Body.Close() }()

	// 403 on a signature made in an organisation's name is the citizen not
	// being its representative. Without onBehalfOf there is no representation
	// to refuse, so the same status is this deployment not holding the right
	// to sign — an operator's problem, reported as e-ID's answer, which the
	// HTTP layer maps to "contact your administrator".
	if resp.StatusCode == http.StatusForbidden && onBehalfOfOrg != "" {
		return "", "", ErrNotRepresentative
	}
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", "", fmt.Errorf("eidsign: e-ID answered %d: %s", resp.StatusCode, string(raw))
	}

	var answer struct {
		SessionID string `json:"sessionID"`
		VC        struct {
			Value string `json:"value"`
		} `json:"vc"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONAnswer)).Decode(&answer); err != nil {
		return "", "", err
	}
	return answer.SessionID, answer.VC.Value, nil
}

// v3PollResult is one look at an e-ID signature session.
type v3PollResult struct {
	State     string
	EndResult string
	// OrgName is the organisation e-ID *confirmed* the citizen signed for.
	OrgName string
	// What a completed session carries, for verification: the signature
	// object as received, the certificate and its level, the person block.
	Signature   json.RawMessage
	CertValue   string
	CertLevel   string
	UserCivilID string
	UserRegNo   string
	// DocumentNumber is the device that answered, which a certificate
	// choice names so that the signature is asked of that same phone.
	DocumentNumber string
}

func (u *usecase) pollV3(ctx context.Context, v3SessionID string) (v3PollResult, error) {
	endpoint := strings.TrimRight(u.cfg.BaseURL, "/") + "/session/" +
		url.PathEscape(v3SessionID) + "?timeoutMs=1000"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return v3PollResult{}, err
	}
	u.setRPAuth(req)

	resp, err := u.client.Do(req)
	if err != nil {
		return v3PollResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return v3PollResult{}, fmt.Errorf("eidsign: poll answered %d", resp.StatusCode)
	}

	var answer struct {
		State  string `json:"state"`
		Result struct {
			EndResult      string `json:"endResult"`
			DocumentNumber string `json:"documentNumber"`
		} `json:"result"`
		Signature json.RawMessage `json:"signature"`
		Cert      struct {
			Value            string `json:"value"`
			CertificateLevel string `json:"certificateLevel"`
		} `json:"cert"`
		User struct {
			CivilID string `json:"civilId"`
			RegNo   string `json:"regNo"`
		} `json:"person"`
		OnBehalfOf struct {
			OrgEtsi string `json:"orgEtsi"`
			OrgName string `json:"orgName"`
		} `json:"onBehalfOf"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONAnswer)).Decode(&answer); err != nil {
		return v3PollResult{}, err
	}

	return v3PollResult{
		State:       answer.State,
		EndResult:   answer.Result.EndResult,
		OrgName:     answer.OnBehalfOf.OrgName,
		Signature:   answer.Signature,
		CertValue:   answer.Cert.Value,
		CertLevel:   answer.Cert.CertificateLevel,
		UserCivilID: answer.User.CivilID,
		UserRegNo:   answer.User.RegNo,

		DocumentNumber: answer.Result.DocumentNumber,
	}, nil
}

// verifyResult checks an approved session's signature against the digest
// this server stored when it opened the ceremony — never one read back from
// e-ID — and the citizen it was opened for.
//
// For a document the digest is the DTBS, and the certificate must be the one
// the citizen chose: it is built into what was signed.
func (u *usecase) verifyResult(st signState, res v3PollResult) (*x509.Certificate, error) {
	signed := st.DocHashB64
	if st.Stage == stageSign {
		signed = st.DTBSB64
		if strings.TrimSpace(res.CertValue) != st.SignerCert {
			return nil, errors.New("eidsign: the signature is not from the certificate the citizen chose")
		}
	}
	digest, err := base64.StdEncoding.DecodeString(signed)
	if err != nil {
		return nil, fmt.Errorf("eidsign: the stored digest is not base64: %w", err)
	}
	return eidrp.VerifySignedDigest(u.cfg.Trust, eidrp.SignedDigest{
		Digest:         digest,
		Signature:      res.Signature,
		CertValue:      res.CertValue,
		CertLevel:      res.CertLevel,
		RequestedLevel: signCertLevel,
		UserCivilID:    res.UserCivilID,
		UserRegNo:      res.UserRegNo,
		SignerID:       st.RegNo,
	})
}
