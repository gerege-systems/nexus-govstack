// Package jwtverify checks a compact RS256 JWS: the one JWT signature check
// shared by the OIDC client (id_tokens from a provider) and the provider
// (id_token_hint it signed itself).
//
// Deliberately narrow: RS256 only, kid required, signature checked before a
// single claim is decoded. "none" and the HMAC family are what alg confusion is
// made of: accepting HS256 would let anybody who has read the public key mint
// tokens with it. Claim rules (iss, aud, exp, nonce) are the caller's.
package jwtverify

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// What went wrong, for callers that word their own refusals. ErrHeader and
// ErrClaims wrap the decoding error (errors.Unwrap returns it).
var (
	ErrNotJWS            = errors.New("not a compact JWS")
	ErrHeader            = errors.New("the header does not parse")
	ErrAlgorithm         = errors.New("not signed with RS256")
	ErrNoKeyID           = errors.New("names no key")
	ErrSignatureEncoding = errors.New("the signature is not base64url")
	ErrSignature         = errors.New("the signature does not verify")
	ErrClaims            = errors.New("the claims do not parse")
)

// Header is the part of a JWS header this package reads.
type Header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// RS256 verifies token with the key keyFor returns for its kid and returns the
// header and the decoded claims. An error from keyFor is returned unchanged.
func RS256(token string, keyFor func(kid string) (*rsa.PublicKey, error)) (Header, map[string]any, error) {
	var header Header
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return header, nil, ErrNotJWS
	}
	if err := decodeSegment(parts[0], &header); err != nil {
		return header, nil, stepError{ErrHeader, err}
	}
	if header.Alg != "RS256" {
		return header, nil, ErrAlgorithm
	}
	if header.Kid == "" {
		return header, nil, ErrNoKeyID
	}
	key, err := keyFor(header.Kid)
	if err != nil {
		return header, nil, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return header, nil, ErrSignatureEncoding
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		return header, nil, ErrSignature
	}
	var claims map[string]any
	if err := decodeSegment(parts[1], &claims); err != nil {
		return header, nil, stepError{ErrClaims, err}
	}
	return header, claims, nil
}

func decodeSegment(segment string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return errors.New("segment is not base64url")
	}
	return json.Unmarshal(raw, into)
}

// stepError is a sentinel (for errors.Is) carrying the decoding error behind it.
type stepError struct{ kind, cause error }

func (e stepError) Error() string        { return e.kind.Error() + ": " + e.cause.Error() }
func (e stepError) Is(target error) bool { return target == e.kind }
func (e stepError) Unwrap() error        { return e.cause }
