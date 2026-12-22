/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * Signing in with Apple.
 *
 * Apple is OpenID Connect, so it runs on the same Client as Google, with three
 * differences. Its client secret is not a string Apple hands out but a JWT this
 * server signs with the team's .p8 key, minted per exchange. It answers with
 * response_mode=form_post — a cross-site POST, which the identity package turns
 * back into a GET so the Lax flow cookie rides along. And the person's name
 * comes only on the first sign-in, in that POST and not in the id_token.
 */

package federation

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

// AppleIssuer is Apple's OpenID Connect issuer, fixed like GoogleIssuer.
const AppleIssuer = "https://appleid.apple.com"

// appleClients keeps the one Apple client the current credentials build, so the
// discovery document and key set are fetched once and not on every sign-in.
// Rebuilt when any credential changes.
var appleClients struct {
	sync.Mutex
	key    string
	client *Client
}

// newApple builds Apple from its four credentials: services id, team id, key id
// and the .p8 private key.
func newApple(values []string, redirectURI string) (Provider, error) {
	clientID, teamID, keyID := values[0], values[1], values[2]
	cacheKey := strings.Join(values, "\x00") + "\x00" + redirectURI

	appleClients.Lock()
	defer appleClients.Unlock()
	if appleClients.client != nil && appleClients.key == cacheKey {
		return appleClients.client, nil
	}
	key, err := parseAppleKey(values[3])
	if err != nil {
		return nil, err
	}
	client := New(Config{
		EnvPrefix:    "APPLE_LOGIN",
		EnvClientID:  "APPLE_LOGIN_CLIENT_ID",
		Issuer:       AppleIssuer,
		ProviderName: "Apple",
		ClientID:     clientID,
		ClientSecretFunc: func() (string, error) {
			return appleClientSecret(key, teamID, keyID, clientID, time.Now())
		},
		RedirectURI: redirectURI,
		Scopes:      []string{"openid", "name", "email"},
		// Apple requires form_post whenever name or email is asked for.
		AuthParams: map[string]string{"response_mode": "form_post"},
	})
	appleClients.key, appleClients.client = cacheKey, client
	return client, nil
}

// parseAppleKey reads the .p8 key however it was pasted: as the PEM file, with
// its newlines escaped as \n, or flattened onto one line by a text field that
// drops them. All three are the same base64 between the same two markers.
func parseAppleKey(raw string) (*ecdsa.PrivateKey, error) {
	body := strings.NewReplacer(
		"-----BEGIN PRIVATE KEY-----", "",
		"-----END PRIVATE KEY-----", "",
		`\n`, "",
	).Replace(raw)
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(body), ""))
	if err != nil {
		return nil, errors.New("the Apple private key is not a .p8 key: " + err.Error())
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.New("the Apple private key is not a .p8 key: " + err.Error())
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("the Apple private key is not a P-256 key")
	}
	return key, nil
}

// appleClientSecret is the ES256 JWT Apple takes as a client secret. Five
// minutes, because it is minted for the one exchange it is sent with; Apple
// allows six months, which is six months of a stolen one working.
func appleClientSecret(key *ecdsa.PrivateKey, teamID, keyID, clientID string, now time.Time) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": keyID})
	claims, _ := json.Marshal(map[string]any{
		"iss": teamID,
		"iat": now.Unix(),
		"exp": now.Add(5 * time.Minute).Unix(),
		"aud": AppleIssuer,
		"sub": clientID,
	})
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	// JWS wants r and s as two fixed 32-byte halves, not ASN.1.
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return signing + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// AppleName reads the name out of the `user` field Apple posts on a first
// sign-in: {"name":{"firstName":…,"lastName":…},"email":…}. Unsigned, so it is
// used only as a display name and only when the id_token carries none.
func AppleName(user string) string {
	var parsed struct {
		Name struct {
			FirstName string `json:"firstName"`
			LastName  string `json:"lastName"`
		} `json:"name"`
	}
	if json.Unmarshal([]byte(user), &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Name.FirstName + " " + parsed.Name.LastName)
}
