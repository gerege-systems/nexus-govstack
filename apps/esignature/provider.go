package main

import (
	"context"
	"crypto"
	"crypto/x509"
	"errors"
	"net/http"
	"time"

	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
)

// provider is where people's signing keys are: on their phones, under a
// national authority. This block never has one. eidMongolia is such a
// provider; another country's is another type with these methods.
type provider interface {
	// knows reports whether id has the form of the provider's own identifiers.
	knows(id string) bool
	// choose asks a person's phone which certificate they will sign with.
	choose(ctx context.Context, id string) (begun, error)
	// chosen is what has become of that.
	chosen(ctx context.Context, state []byte) (outcome, *holder, error)
	// ask has the phone show text and sign a digest, once the PIN is typed.
	// title is what the provider calls the document in the person's history.
	ask(ctx context.Context, h holder, digest []byte, hash crypto.Hash, text, title string) (begun, error)
	// signed is what has become of that. The signature has been checked with
	// the holder's certificate: PKCS #1 v1.5 for RSA, ASN.1 for ECDSA.
	signed(ctx context.Context, state []byte) (outcome, []byte, error)
	// register tells the provider of a finished document, for the page that
	// the QR code in the document leads to.
	register(ctx context.Context, done *pades.Completed, state []byte) error
	// revoked asks the authority, now.
	revoked(ctx context.Context, certificate *x509.Certificate) (bool, error)
	trust() trust
}

type outcome int

const (
	waiting outcome = iota
	approved
	refused
	expired
)

// begun is something the phone was asked. state is the provider's own.
type begun struct {
	state   []byte
	code    string // shown in both places, for the person to compare
	expires time.Time
}

// holder is a person's certificate and the phone that has its key.
type holder struct {
	Certificate []byte `json:"certificate"`
	Device      string `json:"device"`
	// Choice is the request in which it was chosen just now. The signature
	// that follows belongs to it.
	Choice string `json:"choice,omitempty"`
}

// trust is what a signature is checked against. The lists are the authority's
// again for the SDK, which has the national ones when they are empty.
type trust struct {
	authority
	rootsDER, chainDER [][]byte
	tsa                string
	http               *http.Client // to the time stamp authority, OCSP and CRL
}

var (
	errNoCertificate = errors.New("the person has no signing certificate on a phone")
	// errRevoked is final, unlike an authority that does not answer.
	errRevoked = errors.New("the certificate was revoked")
)

// maxText is what fits on the phone's screen.
const maxText = 60
