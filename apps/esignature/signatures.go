package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"time"

	"github.com/digitorus/pkcs7"
	"github.com/digitorus/timestamp"
	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
)

// hashTypes are GovStack's names of the hashes that people's keys sign. Its
// SHA-3 and BLAKE2B are not among what the national authority signs.
var hashTypes = map[string]crypto.Hash{"SHA2-256": crypto.SHA256, "SHA2-384": crypto.SHA384, "SHA2-512": crypto.SHA512}

type pair struct{ R, S *big.Int }

// asn1Signature is an ECDSA signature as X.509 has it, however it came. RSA has
// one form.
func asn1Signature(signature []byte, key crypto.PublicKey) []byte {
	k, ok := key.(*ecdsa.PublicKey)
	if !ok || len(signature) != 2*((k.Curve.Params().BitSize+7)/8) {
		return signature
	}
	half := len(signature) / 2
	out, err := asn1.Marshal(pair{new(big.Int).SetBytes(signature[:half]), new(big.Int).SetBytes(signature[half:])})
	if err != nil {
		return signature
	}
	return out
}

// inFormat is the signature as a library for the format puts it in: JWS, XAdES
// and ASiC want the two numbers of ECDSA one after the other, CAdES and PAdES
// want ASN.1.
func inFormat(format string, signature []byte, key crypto.PublicKey) []byte {
	k, ok := key.(*ecdsa.PublicKey)
	if !ok || format == "CAdES" || format == "PAdES" {
		return signature
	}
	var p pair
	if _, err := asn1.Unmarshal(signature, &p); err != nil {
		return signature
	}
	half := (k.Curve.Params().BitSize + 7) / 8
	out := make([]byte, 2*half)
	p.R.FillBytes(out[:half])
	p.S.FillBytes(out[half:])
	return out
}

func made(key crypto.PublicKey, digest []byte, hash crypto.Hash, signature []byte) bool {
	switch k := key.(type) {
	case *rsa.PublicKey:
		return rsa.VerifyPKCS1v15(k, hash, digest, signature) == nil
	case *ecdsa.PublicKey:
		return ecdsa.VerifyASN1(k, digest, asn1Signature(signature, key))
	}
	return false
}

// stamp gets a time stamp (RFC 3161) on a signature, and checks it.
func (t trust) stamp(ctx context.Context, signature []byte) ([]byte, error) {
	nonce, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 63))
	if err != nil {
		return nil, err
	}
	h := crypto.SHA256.New()
	h.Write(signature)
	question, err := (&timestamp.Request{HashAlgorithm: crypto.SHA256, HashedMessage: h.Sum(nil), Certificates: true, Nonce: nonce}).Marshal()
	if err != nil {
		return nil, err
	}
	address := t.tsa
	if address == "" {
		address = pades.DefaultTSAURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(question))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/timestamp-query")
	res, err := t.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the time stamp authority: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err == nil && res.StatusCode != http.StatusOK {
		err = fmt.Errorf("it answered %d", res.StatusCode)
	}
	if err != nil {
		return nil, fmt.Errorf("the time stamp authority: %w", err)
	}
	got, err := timestamp.ParseResponse(answer)
	if err != nil {
		return nil, fmt.Errorf("the time stamp authority: %w", err)
	}
	if got.Nonce == nil || got.Nonce.Cmp(nonce) != 0 {
		return nil, errors.New("the time stamp answers another question")
	}
	at, err := stampedAt(got.RawToken, signature, t.authority)
	if err != nil {
		return nil, err
	}
	if off := time.Since(at); off > 10*time.Minute || off < -10*time.Minute {
		return nil, fmt.Errorf("the time stamp is %s off this system's clock", off.Round(time.Second))
	}
	return got.RawToken, nil
}

// stampedAt is the time in a time stamp on the signature, issued under the root.
func stampedAt(token, signature []byte, under authority) (time.Time, error) {
	got, err := timestamp.Parse(token) // checks the authority's signature
	if err != nil {
		return time.Time{}, fmt.Errorf("the time stamp cannot be read: %w", err)
	}
	if !got.HashAlgorithm.Available() || got.HashAlgorithm.Size() < crypto.SHA256.Size() {
		return time.Time{}, errors.New("the time stamp has a weak hash")
	}
	h := got.HashAlgorithm.New()
	h.Write(signature)
	if !bytes.Equal(h.Sum(nil), got.HashedMessage) {
		return time.Time{}, errors.New("the time stamp is on something else")
	}
	p7, err := pkcs7.Parse(token)
	if err != nil {
		return time.Time{}, err
	}
	signer := p7.GetOnlySigner()
	// A certificate that names no use is for every use to crypto/x509, and not
	// to RFC 3161.
	if signer == nil || len(signer.ExtKeyUsage) != 1 || signer.ExtKeyUsage[0] != x509.ExtKeyUsageTimeStamping {
		return time.Time{}, errors.New("the time stamp is not of a time stamp authority")
	}
	chain := under.chain.Clone()
	for _, c := range p7.Certificates {
		chain.AddCert(c)
	}
	if _, err := signer.Verify(x509.VerifyOptions{Roots: under.roots, Intermediates: chain, CurrentTime: got.Time,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageTimeStamping}}); err != nil {
		return time.Time{}, fmt.Errorf("the time stamp: %w", err)
	}
	return got.Time, nil
}
