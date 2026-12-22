/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package eid

import (
	"log/slog"
	"os"

	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/config"
	coreeid "github.com/gerege-systems/nexus-govstack/backend/internal/platform/eid/rp"
	"github.com/gerege-systems/nexus-govstack/backend/internal/platform/security"
)

// verificationFromEnv is how an approved session is checked before it becomes
// a signed-in citizen (platform/eid/rp/verify.go).
//
//	EID_VERIFY_RESPONSE  enforce | warn (default) | off
//	EID_ROOT_CA_PEM      extra trust anchors/intermediates, inline (\n-escaped)
//	EID_ROOT_CA_FILE     … or a file
//	EID_CITIZEN_ISSUER_SKIS the CAs allowed to issue a citizen's sign-in
//	                     certificate, as comma-separated Subject Key
//	                     Identifiers (default: e-ID Mongolia Issuing CA). Set
//	                     it with EID_ROOT_CA_* for a CA other than e-ID Mongolia.
//	EID_ACSP_SCHEME_NAME the CA's capabilities.acsp_scheme_name (default smart-id)
//
// The default is warn, not enforce, for the rollout: a deployment first sees
// in its logs that real approvals verify against the embedded chain, then
// sets enforce. "off" in production is logged as the risk it is.
//
// Production refuses to start with anything but enforce unless
// EID_VERIFY_RESPONSE_ALLOW_WARN=true says otherwise (config.ValidateProduction).
func verificationFromEnv() ([]coreeid.Option, bool) {
	mode, known := coreeid.ParseVerifyMode(os.Getenv("EID_VERIFY_RESPONSE"))
	if !known {
		slog.Warn("unknown EID_VERIFY_RESPONSE; using warn", "value", os.Getenv("EID_VERIFY_RESPONSE"))
	}
	acceptUnverified := mode != coreeid.VerifyEnforce
	if mode == coreeid.VerifyOff {
		if config.IsProduction() {
			slog.Warn("EID_VERIFY_RESPONSE=off in production: approved e-ID sessions are taken on the CA's word")
		}
		return []coreeid.Option{coreeid.WithVerification(mode, nil)}, acceptUnverified
	}
	trust, err := config.EIDTrustStoreFromEnv("eid")
	if err != nil {
		slog.Error("eid: embedded trust store unusable; nothing verifies", "error", err)
		return []coreeid.Option{coreeid.WithVerification(coreeid.VerifyOff, nil)}, acceptUnverified
	}
	slog.Info("eid: response verification", "mode", string(mode), "anchors", trust.Anchors, "intermediates", trust.Links, "citizen_issuers", len(trust.CitizenIssuers))
	revocation, known := coreeid.ParseRevocationMode(os.Getenv("EID_REVOCATION"))
	if !known {
		slog.Warn("unknown EID_REVOCATION; using hard-fail", "value", os.Getenv("EID_REVOCATION"))
	}
	if revocation == coreeid.RevocationOff && config.IsProduction() {
		slog.Warn("EID_REVOCATION=off in production: a revoked e-ID certificate still signs its citizen in")
	}
	return []coreeid.Option{
		coreeid.WithVerification(mode, trust),
		coreeid.WithRevocation(revocation),
		coreeid.WithSchemeName(os.Getenv("EID_ACSP_SCHEME_NAME")),
	}, acceptUnverified
}

// deviceLinksFromEnv reads EID_DEVICE_LINK_MODE: v3 (default) hands out the
// dynamic, authCode-protected links (developer.eidmongolia.mn §4.2), the only
// ones the CA opens since 2026-10-02; legacy the static `/dl?sessionId=&vc=`
// link, which that CA now refuses. The session secret v3 needs is sealed with
// INTEGRATION_ENCRYPTION_KEY (security.Sealer).
func deviceLinksFromEnv() (coreeid.Option, coreeid.DeviceLinkMode) {
	mode, known := coreeid.ParseDeviceLinkMode(os.Getenv("EID_DEVICE_LINK_MODE"))
	if !known {
		slog.Warn("unknown EID_DEVICE_LINK_MODE; using v3", "value", os.Getenv("EID_DEVICE_LINK_MODE"))
	}
	if mode == coreeid.DeviceLinkLegacy {
		slog.Warn("EID_DEVICE_LINK_MODE=legacy: e-ID Mongolia stopped opening the static link on 2026-10-02; " +
			"QR and same-device sign-in will not complete there — unset it to use v3")
	}
	if mode == coreeid.DeviceLinkV3 && !security.EncryptionConfigured() {
		slog.Error("EID_DEVICE_LINK_MODE=v3 needs " + security.EncryptionKeyEnv + " to keep the session secret; QR sign-in will fail")
	}
	slog.Info("eid: device links", "mode", string(mode))
	return coreeid.WithDeviceLinks(mode, security.Sealer{}), mode
}
