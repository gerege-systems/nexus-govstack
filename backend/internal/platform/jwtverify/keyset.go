package jwtverify

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"
)

// KeySet holds an issuer's RS256 signing keys by kid, fetched from its JWKS.
//
// A key set is refetched when a token names a kid that is not in it, which is
// what a rotation looks like from here, and at most once a minute so that a
// stream of tokens naming a kid nobody has cannot be turned into a stream of
// requests at the issuer.
type KeySet struct {
	http *http.Client

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
	uri     string
}

const keyRefetchInterval = time.Minute

// NewKeySet returns an empty set that fetches with client.
func NewKeySet(client *http.Client) *KeySet {
	return &KeySet{http: client, keys: map[string]*rsa.PublicKey{}}
}

// Key returns the key kid names, refetching jwksURI when it is not known.
func (k *KeySet) Key(ctx context.Context, jwksURI, kid string) (*rsa.PublicKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.uri != jwksURI {
		// The issuer moved its key set; nothing cached under the old address
		// says anything about the new one.
		k.keys, k.uri, k.fetched = map[string]*rsa.PublicKey{}, jwksURI, time.Time{}
	}
	if key, ok := k.keys[kid]; ok {
		return key, nil
	}
	if time.Since(k.fetched) < keyRefetchInterval {
		return nil, fmt.Errorf("the issuer's key set has no key %q", kid)
	}

	keys, err := fetchJWKS(ctx, k.http, jwksURI)
	if err != nil {
		return nil, err
	}
	k.keys, k.fetched = keys, time.Now()

	key, ok := keys[kid]
	if !ok {
		return nil, fmt.Errorf("the issuer's key set has no key %q", kid)
	}
	return key, nil
}

func fetchJWKS(ctx context.Context, client *http.Client, uri string) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach the issuer's key set: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the issuer answered %d for its key set", res.StatusCode)
	}

	var document struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			Alg string `json:"alg"`
			Use string `json:"use"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&document); err != nil {
		return nil, fmt.Errorf("parse the issuer's key set: %w", err)
	}

	keys := make(map[string]*rsa.PublicKey, len(document.Keys))
	for _, jwk := range document.Keys {
		// Only RSA signing keys are collected. An encryption key or an EC key
		// in the set is not an error — it is simply not something the one
		// algorithm accepted here can be verified with.
		if jwk.Kty != "RSA" || jwk.Kid == "" || (jwk.Use != "" && jwk.Use != "sig") {
			continue
		}
		modulus, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil {
			continue
		}
		exponent, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil {
			continue
		}
		e := new(big.Int).SetBytes(exponent)
		if !e.IsInt64() || e.Int64() > 1<<31 {
			continue
		}
		keys[jwk.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: int(e.Int64())}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("the issuer's key set carries no usable RSA signing key")
	}
	return keys, nil
}
