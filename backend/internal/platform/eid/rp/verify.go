/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	stdcrypto "crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	eid "github.com/gerege-systems/eid-mongolia-sdk-go"
)

// Why a COMPLETE session is not believed on its word.
//
// `endResult == "OK"` is a JSON field on a response from a host this platform
// reaches over TLS with a bearer secret. Anybody who can answer in the CA's
// place — a misrouted DNS name, a proxy in front of it, a compromised CA
// container — can write "OK" and a person block, and until this file existed
// that was a signed-in citizen. The CA's own SDK contract (ca-eidmongolia-mn
// sdk/README.md) says a relying party must never trust endResult alone: it
// verifies that the certificate chains to the national root, is a sign-in
// certificate of at least the level asked for, and that its key signed the
// ACSP_V2 payload this platform's own challenge is part of. The person block
// is then cross-checked against the certificate's subject, so the identity
// that reaches the session is the one the key vouched for.
//
// Verification needs what this platform sent when it started the session —
// the challenge, its name, the interactions string, the callback URL — so the
// client records those per session id (a PendingStore — the platform keeps it
// in the database) and reads them back at every poll.

// VerifyMode is how a failed verification is treated.
type VerifyMode string

const (
	// VerifyEnforce refuses the session: the poll answers an error and the
	// citizen is not signed in.
	VerifyEnforce VerifyMode = "enforce"
	// VerifyWarn logs the failure with its reason and lets the session through.
	// The rollout mode: real approvals are verified in production logs before
	// a byte-level mismatch can lock every citizen out.
	VerifyWarn VerifyMode = "warn"
	// VerifyOff performs no verification. For a CA that does not sign (a mock
	// or a very old one); refused in production by the caller that reads the
	// configuration.
	VerifyOff VerifyMode = "off"
)

// ParseVerifyMode reads EID_VERIFY_RESPONSE. Unset means warn: on until the
// logs of a deployment have shown that its CA and this builder agree.
func ParseVerifyMode(raw string) (VerifyMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "warn":
		return VerifyWarn, true
	case "enforce", "true", "1", "on":
		return VerifyEnforce, true
	case "off", "false", "0":
		return VerifyOff, true
	}
	return VerifyWarn, false
}

// ErrNotVerified is the error every verification failure wraps, so a caller
// can tell "the CA said no" from "the CA's yes could not be trusted".
var ErrNotVerified = errors.New("eid: session not verified")

// certificate levels, ranked. A sign-in certificate must be at least what was
// asked for; QSCD is the CA's name for a qualified certificate on a qualified
// device and ranks with QUALIFIED.
var levelRank = map[string]int{"ADVANCED": 1, "QUALIFIED": 2, "QSCD": 2}

// userChallengePattern is the 32-byte base64url value the phone generated.
var userChallengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// acspContext is what this platform sent at initiate and needs back at poll.
type acspContext struct {
	RPChallenge        string
	RelyingPartyName   string
	InteractionsB64    string
	InitialCallbackURL string
	// FlowTypes are the ways the citizen could have approved this session:
	// the CA reports which one was used and it must be one of these.
	FlowTypes []string
	// RequestedLevel is the certificate level asked for.
	RequestedLevel string
	CreatedAt      time.Time

	// What a v3 device link is built from (devicelink.go): the CA's session
	// token and link base, the sessionSecret sealed (never in the clear, never
	// to a browser or a log), and when the start answer arrived — the zero of
	// elapsedSeconds. DeviceLinkV3 says the links handed out were v3.
	DeviceLinkV3        bool      `json:",omitempty"`
	SessionToken        string    `json:",omitempty"`
	SessionSecretSealed []byte    `json:",omitempty"`
	DeviceLinkBase      string    `json:",omitempty"`
	ReceivedAt          time.Time `json:",omitzero"`
}

// signedSession is the part of the session response the verifier reads.
type signedSession struct {
	SignatureProtocol   string
	InteractionTypeUsed string
	CertValue           string
	CertLevel           string
	Signature           *signatureBlock
	// UserCivilID is what the person block claims; cross-checked against
	// the certificate's subject serial number (PNOMN-<civil id>).
	UserCivilID string
}

type signatureBlock struct {
	Value         string `json:"value"`
	ServerRandom  string `json:"serverRandom"`
	UserChallenge string `json:"userChallenge"`
	FlowType      string `json:"flowType"`
	// InitialCallbackURL is the callback the CA drew into the signed payload
	// (ca-eidmongolia-mn !191): "" for a v3 QR and, with legacy links off, a
	// push; the RP's callback for Web2App/App2App and legacy links. Absent
	// from a CA before that change — nil, not "".
	InitialCallbackURL *string `json:"initialCallbackUrl"`
	SignatureAlgorithm string  `json:"signatureAlgorithm"`
	SignatureProtocol  string  `json:"signatureProtocol"`
	Parameters         *struct {
		HashAlgorithm    string `json:"hashAlgorithm"`
		MaskGenAlgorithm *struct {
			Algorithm  string `json:"algorithm"`
			Parameters struct {
				HashAlgorithm string `json:"hashAlgorithm"`
			} `json:"parameters"`
		} `json:"maskGenAlgorithm"`
		SaltLength int `json:"saltLength"`
	} `json:"signatureAlgorithmParameters"`
}

// verifier holds the trust store and the scheme name.
type verifier struct {
	trust      *TrustStore
	schemeName string
	now        func() time.Time
	// revocation is nil when nobody asks (WithRevocation).
	revocation     eid.RevocationChecker
	revocationMode RevocationMode
}

// verify checks one approved session against what was sent. It returns nil
// when the certificate chains to an anchor through a citizen issuer, is a
// sign-in certificate of at least the requested level, its key signed the
// ACSP_V2 payload rebuilt from this platform's own values plus the response's
// randoms, and the person block names the same citizen as the certificate.
func (v *verifier) verify(sent *acspContext, got *signedSession) (leaf, issuer *x509.Certificate, err error) {
	if v == nil || v.trust == nil {
		return nil, nil, fmt.Errorf("%w: no trust store", ErrNotVerified)
	}
	if sent == nil {
		return nil, nil, fmt.Errorf("%w: no record of what this platform sent for the session (restarted, or another instance started it)", ErrNotVerified)
	}
	sig := got.Signature
	if sig == nil || strings.TrimSpace(sig.Value) == "" {
		return nil, nil, fmt.Errorf("%w: the response carries no signature", ErrNotVerified)
	}
	protocol := firstNonEmpty(got.SignatureProtocol, sig.SignatureProtocol)
	if protocol != "ACSP_V2" {
		return nil, nil, fmt.Errorf("%w: signature protocol %q, expected ACSP_V2", ErrNotVerified, protocol)
	}
	serverRandom, err := base64.StdEncoding.DecodeString(sig.ServerRandom)
	if err != nil || len(serverRandom) < 18 {
		return nil, nil, fmt.Errorf("%w: serverRandom missing or too short", ErrNotVerified)
	}
	if !userChallengePattern.MatchString(sig.UserChallenge) {
		return nil, nil, fmt.Errorf("%w: userChallenge is not a 32-byte base64url value", ErrNotVerified)
	}
	if !slices.Contains(sent.FlowTypes, sig.FlowType) {
		return nil, nil, fmt.Errorf("%w: flowType %q was not offered (%s)", ErrNotVerified, sig.FlowType, strings.Join(sent.FlowTypes, ","))
	}
	if strings.TrimSpace(got.InteractionTypeUsed) == "" {
		return nil, nil, fmt.Errorf("%w: interactionTypeUsed is missing", ErrNotVerified)
	}

	// The certificate: parse, chain, purpose, level, validity.
	der, err := base64.StdEncoding.DecodeString(strings.TrimSpace(got.CertValue))
	if err != nil || len(der) == 0 {
		return nil, nil, fmt.Errorf("%w: the certificate is missing or not base64", ErrNotVerified)
	}
	crt, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: the certificate does not parse: %w", ErrNotVerified, err)
	}
	now := time.Now()
	if v.now != nil {
		now = v.now()
	}
	chains, err := crt.Verify(x509.VerifyOptions{
		Roots:         v.trust.Roots,
		Intermediates: v.trust.Intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("%w: the certificate does not chain to a trusted CA: %w", ErrNotVerified, err)
	}
	issuer, err = v.citizenIssuer(crt, chains)
	if err != nil {
		return nil, nil, err
	}
	if got.CertLevel != "" && levelRank[got.CertLevel] == 0 {
		return nil, nil, fmt.Errorf("%w: unknown certificate level %q", ErrNotVerified, got.CertLevel)
	}
	if err := levelInCertificate(crt, got.CertLevel, "ACSP_V2"); err != nil {
		return nil, nil, err
	}
	if want := levelRank[strings.ToUpper(strings.TrimSpace(sent.RequestedLevel))]; want > 0 && levelRank[got.CertLevel] < want {
		return nil, nil, fmt.Errorf("%w: certificate level %q is below the requested %s", ErrNotVerified, got.CertLevel, sent.RequestedLevel)
	}

	callback, err := signedCallback(sent, sig)
	if err != nil {
		return nil, nil, err
	}

	// The signature over the payload rebuilt from what was sent and returned.
	hash, err := negotiatedHash(sig)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrNotVerified, err)
	}
	digest := acspDigest(hash, acspParams{
		SchemeName:          v.schemeName,
		ServerRandom:        sig.ServerRandom,
		RPChallenge:         sent.RPChallenge,
		UserChallenge:       sig.UserChallenge,
		RelyingPartyName:    sent.RelyingPartyName,
		BrokeredRpName:      "",
		InteractionsB64:     sent.InteractionsB64,
		InteractionTypeUsed: got.InteractionTypeUsed,
		InitialCallbackURL:  callback,
		FlowType:            sig.FlowType,
	})
	signature, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig.Value))
	if err != nil {
		return nil, nil, fmt.Errorf("%w: the signature is not base64", ErrNotVerified)
	}
	if err := verifySignature(crt, sig.SignatureAlgorithm, hash, digest, signature); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrNotVerified, err)
	}

	// The person block must be the certificate's subject. The CA writes the
	// ETSI identifier into SERIALNUMBER (PNOMN-<civil id>); a person block that
	// names somebody else would be an identity the key never vouched for.
	//
	// A foreigner's certificate (PNO<country>-<passport>) is refused, as it
	// always was: the account is keyed by kernel/eid.UserEtsi, which writes
	// PNOMN- whatever the country, so two passports with one number would be
	// one account. Admitting them means carrying the full serial through.
	//
	// Both sides are required. The check used to be skipped when either was
	// empty, and an empty civil id sends the sign-in to the registration
	// number (accounts.ResolveOrProvisionEIDUser) — a field no key signs — so a
	// response that left civil_id out could name anybody.
	civilID := strings.TrimSpace(got.UserCivilID)
	serial := strings.TrimSpace(crt.Subject.SerialNumber)
	if civilID == "" || !strings.HasPrefix(serial, "PNOMN-") {
		return nil, nil, fmt.Errorf("%w: the person block or the certificate carries no Mongolian civil id to bind the identity to", ErrNotVerified)
	}
	if serial != "PNOMN-"+civilID {
		// Neither value is quoted: both are the citizen's civil id, and this
		// error is logged.
		return nil, nil, fmt.Errorf("%w: the person block is not the certificate's subject", ErrNotVerified)
	}
	return crt, issuer, nil
}

// signedCallback is the initialCallbackUrl the payload was signed over.
//
// The CA now says which one it drew (signature.initialCallbackUrl), because it
// depends on the flow: empty for a v3 QR scan and for a push once legacy links
// are off, the relying party's own callback otherwise. It is taken only when it
// is empty or byte-identical to the callback this platform sent — the CA may
// leave the callback out of a signature, never put another one in — and a
// same-device approval (Web2App/App2App) must carry this platform's own
// callback, since the callback is what made the session same-device. A CA that
// does not send the field is read as before: the callback that was sent.
func signedCallback(sent *acspContext, sig *signatureBlock) (string, error) {
	sameDevice := sig.FlowType == LinkWeb2App || sig.FlowType == LinkApp2App
	if sig.InitialCallbackURL == nil {
		return sent.InitialCallbackURL, nil
	}
	got := *sig.InitialCallbackURL
	switch {
	case sameDevice && (sent.InitialCallbackURL == "" || got != sent.InitialCallbackURL):
		return "", fmt.Errorf("%w: a %s approval must be signed over this platform's own callback", ErrNotVerified, sig.FlowType)
	case got != "" && got != sent.InitialCallbackURL:
		return "", fmt.Errorf("%w: the signed initialCallbackUrl is not the one this platform sent", ErrNotVerified)
	}
	return got, nil
}

// citizenIssuer requires the CA that issued crt to be a citizen issuer
// (TrustStore.CitizenIssuers). The Organization Issuing CA chains to the same
// root and issues clientAuth certificates too; without this an organisation's
// certificate with a PNOMN serial in its subject would sign somebody in. The
// issuer is the chain element directly above the leaf, identified by its
// Subject Key Identifier, or the leaf's Authority Key Identifier when the
// issuer carries none. Any verified chain through an allowed issuer will do:
// a re-issued CA certificate (same key, new serial) yields one chain per copy.
func (v *verifier) citizenIssuer(crt *x509.Certificate, chains [][]*x509.Certificate) (*x509.Certificate, error) {
	issuerName := ""
	for _, chain := range chains {
		ski := crt.AuthorityKeyId
		var issuer *x509.Certificate
		if len(chain) > 1 {
			issuer = chain[1]
			issuerName = chain[1].Subject.CommonName
			if len(chain[1].SubjectKeyId) > 0 {
				ski = chain[1].SubjectKeyId
			}
		}
		if len(ski) > 0 && v.trust.CitizenIssuers[hex.EncodeToString(ski)] {
			return issuer, nil
		}
	}
	if issuerName == "" {
		issuerName = crt.Issuer.CommonName
	}
	return nil, fmt.Errorf("%w: the certificate's issuer %q is not a citizen sign-in CA", ErrNotVerified, issuerName)
}

// levelInCertificate refuses a response that claims a higher level than the
// certificate itself supports: certificateLevel is a JSON field beside the
// certificate, and only the certificate is signed by the CA.
func levelInCertificate(crt *x509.Certificate, claimed, protocol string) error {
	supported, err := eid.CertificateLevelOf(crt, protocol)
	if err != nil {
		return fmt.Errorf("%w: the certificate's level cannot be read: %w", ErrNotVerified, err)
	}
	if levelRank[claimed] > levelRank[string(supported)] {
		return fmt.Errorf("%w: the response claims level %s, the certificate supports %s", ErrNotVerified, claimed, supported)
	}
	return nil
}

// negotiatedHash is the hash the CA signed with. For rsassa-pss it is the one
// named in the parameters (MGF1 must use the same, salt must be its length,
// so a downgrade cannot hide in the parameters); for the PKCS#1 v1.5 names it
// is the one in the name; the legacy ECDSA credential is SHA-256 only.
func negotiatedHash(sig *signatureBlock) (stdcrypto.Hash, error) {
	alg := strings.TrimSpace(sig.SignatureAlgorithm)
	switch alg {
	case "", "rsassa-pss":
		p := sig.Parameters
		if p == nil {
			return 0, fmt.Errorf("rsassa-pss without signatureAlgorithmParameters")
		}
		h, ok := hashByName(p.HashAlgorithm)
		if !ok {
			return 0, fmt.Errorf("unknown hash %q", p.HashAlgorithm)
		}
		if p.MaskGenAlgorithm != nil && p.MaskGenAlgorithm.Parameters.HashAlgorithm != "" {
			if mgf, _ := hashByName(p.MaskGenAlgorithm.Parameters.HashAlgorithm); mgf != h {
				return 0, fmt.Errorf("MGF1 hash differs from the signature hash")
			}
		}
		if p.SaltLength != 0 && p.SaltLength != h.Size() {
			return 0, fmt.Errorf("salt length %d is not the hash length", p.SaltLength)
		}
		return h, nil
	case "sha256WithRSAEncryption":
		return stdcrypto.SHA256, nil
	case "sha384WithRSAEncryption":
		return stdcrypto.SHA384, nil
	case "sha512WithRSAEncryption":
		return stdcrypto.SHA512, nil
	case "ecdsa-with-SHA256":
		return stdcrypto.SHA256, nil
	}
	return 0, fmt.Errorf("unknown signature algorithm %q", alg)
}

func hashByName(name string) (stdcrypto.Hash, bool) {
	switch strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(name), "-", "")) {
	case "SHA256":
		return stdcrypto.SHA256, true
	case "SHA384":
		return stdcrypto.SHA384, true
	case "SHA512":
		return stdcrypto.SHA512, true
	}
	return 0, false
}

func verifySignature(crt *x509.Certificate, alg string, hash stdcrypto.Hash, digest, signature []byte) error {
	switch strings.TrimSpace(alg) {
	case "", "rsassa-pss":
		pub, ok := crt.PublicKey.(*rsa.PublicKey)
		if !ok {
			return fmt.Errorf("rsassa-pss with a %T key", crt.PublicKey)
		}
		if err := rsa.VerifyPSS(pub, hash, digest, signature, &rsa.PSSOptions{SaltLength: hash.Size(), Hash: hash}); err != nil {
			return fmt.Errorf("rsassa-pss signature does not verify")
		}
		return nil
	case "sha256WithRSAEncryption", "sha384WithRSAEncryption", "sha512WithRSAEncryption":
		pub, ok := crt.PublicKey.(*rsa.PublicKey)
		if !ok {
			return fmt.Errorf("%s with a %T key", alg, crt.PublicKey)
		}
		if err := rsa.VerifyPKCS1v15(pub, hash, digest, signature); err != nil {
			return fmt.Errorf("%s signature does not verify", alg)
		}
		return nil
	case "ecdsa-with-SHA256":
		pub, ok := crt.PublicKey.(*ecdsa.PublicKey)
		if !ok {
			return fmt.Errorf("ecdsa-with-SHA256 with a %T key", crt.PublicKey)
		}
		if !ecdsa.VerifyASN1(pub, digest, signature) {
			return fmt.Errorf("ecdsa signature does not verify")
		}
		return nil
	}
	return fmt.Errorf("unknown signature algorithm %q", alg)
}

// userChallengeVerifierPattern bounds what a return address may carry as
// userChallengeVerifier: base64url, no padding. The e-ID app sends 43
// characters (32 random bytes); the bounds only keep junk out.
var userChallengeVerifierPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)

// ValidUserChallengeVerifier says whether v has the shape of a verifier.
func ValidUserChallengeVerifier(v string) bool {
	return userChallengeVerifierPattern.MatchString(v)
}

// UserChallengeMatches says whether verifier is the preimage of the
// userChallenge the citizen's device signed: BASE64URL(SHA-256(verifier)).
//
// After a same-device approval the e-ID app opens the return address with the
// verifier appended. The userChallenge is inside the signed ACSP_V2 payload, so
// a return that carries its preimage came from the device that approved — not
// from a link somebody else started and mailed. Compared in constant time.
func UserChallengeMatches(verifier, userChallenge string) bool {
	if verifier == "" || userChallenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(userChallenge)) == 1
}

// Keep the hash packages linked: crypto.Hash.New panics for an unregistered hash.
var _ = sha256.New
var _ = sha512.New
