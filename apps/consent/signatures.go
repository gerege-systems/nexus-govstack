package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5"
)

const (
	// methodJWS is a signature by the person's own certificate, which the block
	// checks: an RS, PS or ES signature over the payload, as in a JWS, whose
	// protected header has the certificate (x5c).
	methodJWS = "jws-x5c"
	// methodAttested is for anything else that a person did to agree, on paper
	// or on a screen. The system that sends it answers for it, and
	// verificationArtifact says what it was.
	methodAttested = "attested"

	signedByIndividual = "individual"
	signedByDelegate   = "delegate"
)

// Signature is a person's, over what they agreed to.
type Signature struct {
	ID        string `json:"id,omitempty"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
	signedPart
}

// signedPart is what the payload is made of.
type signedPart struct {
	VerificationMethod           string `json:"verificationMethod"`
	VerificationPayload          string `json:"verificationPayload"`
	VerificationPayloadHash      string `json:"verificationPayloadHash"`
	VerificationArtifact         string `json:"verificationArtifact,omitempty"`
	VerificationSignedBy         string `json:"verificationSignedBy"`
	VerificationSignedAs         string `json:"verificationSignedAs,omitempty"`
	VerificationJWSHeader        string `json:"verificationJwsHeader,omitempty"`
	Timestamp                    string `json:"timestamp"`
	SignedWithoutObjectReference bool   `json:"signedWithoutObjectReference"`
	ObjectType                   string `json:"objectType,omitempty"`
	ObjectReference              string `json:"objectReference,omitempty"`
}

// roots are who issues the certificates that people sign with.
type roots struct{ pool *x509.CertPool }

// rootsFromFile is nil without a file: then only attested signatures are taken.
func rootsFromFile(path string) (*roots, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("SIGNATURE_CA_FILE: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, errors.New("SIGNATURE_CA_FILE has no certificate in PEM")
	}
	return &roots{pool}, nil
}

// unsigned is a signature ready for signing over what, the serialized consent.
// revision is what it refers to, or empty before the record exists.
func unsigned(part signedPart, what, revision string, signer Individual) (Signature, error) {
	if part.VerificationMethod == "" {
		part.VerificationMethod = methodJWS
	}
	if part.VerificationSignedAs == "" {
		part.VerificationSignedAs = signedByIndividual
	}
	if part.VerificationSignedBy == "" {
		if part.VerificationSignedBy = signer.ExternalID; signer.ExternalID == "" {
			part.VerificationSignedBy = signer.ID
		}
	}
	part.VerificationPayload, part.VerificationPayloadHash = what, digest(what)
	part.VerificationJWSHeader = ""
	part.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	part.SignedWithoutObjectReference = revision == ""
	part.ObjectType, part.ObjectReference = "revision", revision
	payload, err := json.Marshal(part)
	return Signature{Payload: string(payload), signedPart: part}, err
}

// checkSignature says what is wrong with a signature over what, given by or for
// the individual.
func (c *consent) checkSignature(s Signature, what string, individual Individual, now time.Time) error {
	var signed signedPart
	if err := json.Unmarshal([]byte(s.Payload), &signed); err != nil {
		return invalid("the signature's payload is not the JSON of its fields")
	}
	// The header can be known only when the certificate is chosen, after the
	// payload was made. The JWS itself covers it.
	header := s.VerificationJWSHeader
	if signed.VerificationJWSHeader == "" {
		signed.VerificationJWSHeader = header
	}
	at, err := time.Parse(time.RFC3339Nano, signed.Timestamp)
	switch {
	case signed != s.signedPart:
		return invalid("the signature's payload says something else than its fields")
	case s.VerificationPayload != what || s.VerificationPayloadHash != digest(what):
		return invalid("the signature is over something else than this consent")
	case s.Signature == "":
		return invalid("the signature is empty")
	case err != nil || at.After(now.Add(5*time.Minute)):
		return invalid("the signature's timestamp is not a time that has been")
	case s.VerificationSignedBy == "":
		return invalid("verificationSignedBy must say who signed")
	case s.VerificationSignedAs != signedByIndividual && s.VerificationSignedAs != signedByDelegate:
		return invalid("verificationSignedAs must be individual or delegate")
	}
	switch s.VerificationMethod {
	case methodAttested:
		if s.VerificationArtifact == "" {
			return invalid("an attested signature needs a verificationArtifact")
		}
		return nil
	case methodJWS:
		return c.checkJWS(s, header, individual, now)
	}
	return invalid("verificationMethod must be " + methodJWS + " or " + methodAttested)
}

var algorithms = []jose.SignatureAlgorithm{jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512, jose.ES256, jose.ES384, jose.ES512}

// etsi is what stands before a person's number in a certificate (ETSI EN 319
// 412-1), PNOMN- for a Mongolian civil number.
var etsi = regexp.MustCompile(`^[A-Z]{5}-`)

func (c *consent) checkJWS(s Signature, header string, individual Individual, now time.Time) error {
	if c.roots == nil {
		return conflict("NO_SIGNATURE_CA", "this block is not set up to check signatures of certificates")
	}
	jws, err := jose.ParseDetached(header+".."+s.Signature, []byte(s.Payload), algorithms)
	if err != nil {
		return invalid("verificationJwsHeader and signature are not those of a JWS")
	}
	chains, err := jws.Signatures[0].Protected.Certificates(x509.VerifyOptions{Roots: c.roots.pool, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	if err != nil {
		return invalid("the signer's certificate is not from an issuer this block trusts, or is not valid now")
	}
	certificate := chains[0][0]
	if _, err := jws.Verify(certificate.PublicKey); err != nil {
		return invalid("the signature does not match")
	}
	number := etsi.ReplaceAllString(certificate.Subject.SerialNumber, "")
	if number == "" || etsi.ReplaceAllString(s.VerificationSignedBy, "") != number {
		return invalid("the certificate is not of the person in verificationSignedBy")
	}
	if s.VerificationSignedAs == signedByIndividual && etsi.ReplaceAllString(individual.ExternalID, "") != number {
		return invalid("the certificate is not of the individual")
	}
	return nil
}

// keepSignature seals a signature of a record and returns its id. One with an
// id is the prepared one, now signed.
func (c *consent) keepSignature(ctx context.Context, tx pgx.Tx, record string, s *Signature) (int64, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	sealed := c.Seal(raw, "signature:"+record)
	if s.ID != "" {
		id, err := number(s.ID, "the signature's id")
		if err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, `UPDATE signatures SET sealed = $2, signed = true WHERE id = $1`, id, sealed)
		return id, err
	}
	var id int64
	hash := c.Fingerprint([]byte(s.Payload))
	err = tx.QueryRow(ctx, `INSERT INTO signatures (record_id, sealed, signed, payload_hash) VALUES ($1, $2, $3, $4)
		ON CONFLICT DO NOTHING RETURNING id`, record, sealed, s.Signature != "", hash).Scan(&id)
	forgotten := false
	if err == nil { // looked up after it, for the insert waits for whoever forgets the same one
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM forgotten_payloads WHERE payload_hash = $1)`, hash).Scan(&forgotten)
	}
	if forgotten || errors.Is(err, pgx.ErrNoRows) {
		return 0, conflict("SIGNATURE_USED", "this signature was given before; a new consent needs a new one")
	}
	s.ID = strconv.FormatInt(id, 10)
	return id, err
}

func (c *consent) openSignature(id int64, record string, sealed []byte) (*Signature, error) {
	raw, err := c.Open(sealed, "signature:"+record)
	if err != nil {
		return nil, err
	}
	s := &Signature{}
	err = json.Unmarshal(raw, s)
	s.ID = strconv.FormatInt(id, 10)
	return s, err
}
