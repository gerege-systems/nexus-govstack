/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
	"github.com/gerege-systems/nexus-govstack/backend/internal/domain/auth"
	"github.com/google/uuid"
)

// softAuthenticator is a passkey held in memory: what a phone's secure
// element does, done in the test so the whole ceremony runs against the real
// library with nothing mocked on the server side.
type softAuthenticator struct {
	key    *ecdsa.PrivateKey
	id     []byte
	rpID   string
	origin string
	count  uint32
}

var b64 = base64.RawURLEncoding

func (a *softAuthenticator) clientData(kind, challenge string) []byte {
	data, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": a.origin})
	return data
}

func (a *softAuthenticator) authData(flags byte, attested []byte) []byte {
	rp := sha256.Sum256([]byte(a.rpID))
	a.count++
	out := append([]byte{}, rp[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, a.count)
	return append(out, attested...)
}

func (a *softAuthenticator) register(t *testing.T, challenge string) json.RawMessage {
	t.Helper()
	cose, err := cbor.Marshal(map[int]any{
		1: 2, 3: -7, -1: 1,
		-2: a.key.X.FillBytes(make([]byte, 32)),
		-3: a.key.Y.FillBytes(make([]byte, 32)),
	})
	if err != nil {
		t.Fatal(err)
	}
	attested := make([]byte, 16) // AAGUID, all zero
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(a.id)))
	attested = append(attested, a.id...)
	attested = append(attested, cose...)
	object, err := cbor.Marshal(map[string]any{
		"fmt": "none", "attStmt": map[string]any{}, "authData": a.authData(0x45, attested), // UP|UV|AT
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", challenge)),
			"attestationObject": b64.EncodeToString(object),
		},
	})
	return body
}

func (a *softAuthenticator) assert(t *testing.T, challenge, userHandle string) json.RawMessage {
	t.Helper()
	data := a.authData(0x05, nil) // UP|UV
	client := a.clientData("webauthn.get", challenge)
	digest := sha256.Sum256(client)
	signed := sha256.Sum256(append(append([]byte{}, data...), digest[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, a.key, signed[:])
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(a.id), "rawId": b64.EncodeToString(a.id), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON":    b64.EncodeToString(client),
			"authenticatorData": b64.EncodeToString(data),
			"signature":         b64.EncodeToString(signature),
			"userHandle":        b64.EncodeToString([]byte(userHandle)),
		},
	})
	return body
}

type ceremony struct {
	Ceremony string `json:"ceremony"`
	Options  struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
			RPID      string `json:"rpId"`
			RP        struct {
				ID string `json:"id"`
			} `json:"rp"`
		} `json:"publicKey"`
	} `json:"options"`
}

func call(t *testing.T, handler http.HandlerFunc, ctx context.Context, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler(recorder, request)
	return recorder
}

func TestAPasskeyIsRegisteredAndSignsIn(t *testing.T) {
	t.Setenv("PUBLIC_ORIGIN", "https://nexus.test")
	pool := openPool(t)
	h := secondFactorHandlers(pool)
	userID := seedUser(t, pool)
	sessions := auth.NewSessionStore(pool, 0)
	token, _, err := sessions.Create(context.Background(), userID, "", "password", "test-agent", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	signedIn := auth.WithUserContext(context.Background(), auth.UserClaims{UserID: userID})

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	device := &softAuthenticator{key: key, id: []byte(uuid.NewString()), rpID: "nexus.test", origin: "https://nexus.test"}

	// Register.
	res := call(t, h.HandlePasskeyRegisterBegin, signedIn, token, `{}`)
	if res.Code != http.StatusOK {
		t.Fatalf("register begin: %d %s", res.Code, res.Body.String())
	}
	var begun ceremony
	if err := json.Unmarshal(res.Body.Bytes(), &begun); err != nil {
		t.Fatal(err)
	}
	if begun.Options.PublicKey.RP.ID != "nexus.test" {
		t.Fatalf("the relying party is %q, not the web origin's host", begun.Options.PublicKey.RP.ID)
	}
	finish, _ := json.Marshal(map[string]any{
		"ceremony": begun.Ceremony, "name": "Test phone",
		"credential": device.register(t, begun.Options.PublicKey.Challenge),
	})
	if res := call(t, h.HandlePasskeyRegisterFinish, signedIn, token, string(finish)); res.Code != http.StatusCreated {
		t.Fatalf("register finish: %d %s", res.Code, res.Body.String())
	}
	// The ceremony is spent.
	if res := call(t, h.HandlePasskeyRegisterFinish, signedIn, token, string(finish)); res.Code == http.StatusCreated {
		t.Fatal("a registration ceremony was used twice")
	}

	// Sign in with it, naming nobody.
	login := func(origin string) *httptest.ResponseRecorder {
		res := call(t, h.HandlePasskeyLoginBegin, context.Background(), "", `{}`)
		if res.Code != http.StatusOK {
			t.Fatalf("login begin: %d %s", res.Code, res.Body.String())
		}
		var begun ceremony
		if err := json.Unmarshal(res.Body.Bytes(), &begun); err != nil {
			t.Fatal(err)
		}
		device.origin = origin
		body, _ := json.Marshal(map[string]any{
			"ceremony": begun.Ceremony, "credential": device.assert(t, begun.Options.PublicKey.Challenge, userID),
		})
		return call(t, h.HandlePasskeyLoginFinish, context.Background(), "", string(body))
	}
	if res := login("https://nexus.test"); res.Code != http.StatusOK || len(res.Result().Cookies()) == 0 {
		t.Fatalf("passkey sign-in: %d %s", res.Code, res.Body.String())
	}
	// An answer made for another site's origin is refused.
	if res := login("https://evil.test"); res.Code != http.StatusUnauthorized {
		t.Fatalf("an assertion from another origin: %d %s", res.Code, res.Body.String())
	}

	var method string
	if err := pool.QueryRow(context.Background(),
		`SELECT auth_method FROM workspace.sessions WHERE user_id = $1::uuid ORDER BY created_at DESC LIMIT 1`,
		userID).Scan(&method); err != nil || method != "passkey" {
		t.Fatalf("the session records %q (%v), want passkey", method, err)
	}
}
