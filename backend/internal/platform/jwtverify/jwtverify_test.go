package jwtverify

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
)

func sign(t *testing.T, key *rsa.PrivateKey, header, claims string) string {
	t.Helper()
	enc := base64.RawURLEncoding.EncodeToString
	input := enc([]byte(header)) + "." + enc([]byte(claims))
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + enc(sig)
}

func TestRS256AcceptsOnlyAValidKidBearingRS256Token(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	keyFor := func(kid string) (*rsa.PublicKey, error) {
		if kid != "k1" {
			return nil, errors.New("unknown key")
		}
		return &key.PublicKey, nil
	}

	_, claims, err := RS256(sign(t, key, `{"alg":"RS256","kid":"k1"}`, `{"sub":"x"}`), keyFor)
	if err != nil || claims["sub"] != "x" {
		t.Fatalf("a valid token was refused: %v %v", claims, err)
	}

	for name, tc := range map[string]struct {
		token string
		want  error
	}{
		"two parts":   {"a.b", ErrNotJWS},
		"bad header":  {"!!!.e30.sig", ErrHeader},
		"HS256":       {sign(t, key, `{"alg":"HS256","kid":"k1"}`, `{}`), ErrAlgorithm},
		"none":        {sign(t, key, `{"alg":"none","kid":"k1"}`, `{}`), ErrAlgorithm},
		"no kid":      {sign(t, key, `{"alg":"RS256"}`, `{}`), ErrNoKeyID},
		"wrong key":   {sign(t, other, `{"alg":"RS256","kid":"k1"}`, `{}`), ErrSignature},
		"bad sig b64": {"eyJhbGciOiJSUzI1NiIsImtpZCI6ImsxIn0.e30.!!!", ErrSignatureEncoding},
	} {
		if _, _, err := RS256(tc.token, keyFor); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", name, err, tc.want)
		}
	}
}
