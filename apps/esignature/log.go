package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// record is what the log keeps of something that happened: a signature, or a
// change to a certificate.
type record struct {
	ID            int64     `json:"id"`
	At            time.Time `json:"at"`
	Action        string    `json:"action"`
	SignatureID   string    `json:"signatureId,omitempty"`
	Client        string    `json:"client"`
	SignatureType string    `json:"signatureType,omitempty"`
	CertificateID string    `json:"certificateId,omitempty"`
	HashType      string    `json:"hashType,omitempty"`
	Hash          []byte    `json:"hash,omitempty"`
	Signature     []byte    `json:"signature,omitempty"`
	Certificate   string    `json:"certificate,omitempty"`
	Stamp         []byte    `json:"signatureTimestamp,omitempty"`
	Status        string    `json:"status"`
	Message       string    `json:"message,omitempty"`
}

// logLock is held from choosing a line's number to the end of its transaction,
// so that the lines are in one row.
const logLock = 0x657369676e

func chained(previous string, raw []byte) string {
	inner := sha256.Sum256(raw)
	h := sha256.Sum256([]byte(previous + "\n" + hex.EncodeToString(inner[:])))
	return hex.EncodeToString(h[:])
}

func aboutLine(id int64) string { return "log:" + strconv.FormatInt(id, 10) }

func (e *esignature) write(ctx context.Context, tx pgx.Tx, individual string, r record) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(logLock)); err != nil {
		return err
	}
	var previous string
	if err := tx.QueryRow(ctx, `SELECT id, hash FROM log ORDER BY id DESC LIMIT 1`).Scan(&r.ID, &previous); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	r.ID, r.At = r.ID+1, time.Now().UTC().Truncate(time.Microsecond)
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	hash := chained(previous, raw)
	_, err = tx.Exec(ctx, `INSERT INTO log (id, at, request_id, person_print, sealed, previous, hash, signature) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		r.ID, r.At, r.SignatureID, e.print(individual), e.Seal(raw, aboutLine(r.ID)), previous, hash, b64(ed25519.Sign(e.SigningKey(), []byte(hash))))
	return err
}

// line is one of the log, with what proves it.
type line struct {
	id                        int64
	raw                       []byte
	previous, hash, signature string
	wrong                     string // why it is not to be believed
}

func (e *esignature) lines(ctx context.Context, where string, args ...any) ([]line, error) {
	rows, err := e.DB().Query(ctx, `SELECT id, at, request_id, sealed, previous, hash, signature FROM log WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	public := e.SigningKey().Public().(ed25519.PublicKey)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (line, error) {
		var l line
		var at time.Time
		var request string
		var sealed []byte
		if err := row.Scan(&l.id, &at, &request, &sealed, &l.previous, &l.hash, &l.signature); err != nil {
			return l, err
		}
		raw, err := e.Open(sealed, aboutLine(l.id))
		var r record
		if err == nil {
			err = json.Unmarshal(raw, &r)
		}
		signature, _ := base64.StdEncoding.DecodeString(l.signature) // what is not base64 does not verify
		switch {
		case err != nil:
			l.wrong = "it cannot be read"
		case chained(l.previous, raw) != l.hash:
			l.wrong = "its hash is not of what it says"
		case !ed25519.Verify(public, []byte(l.hash), signature):
			l.wrong = "this block did not sign it"
		// These are beside the record, to search by.
		case r.ID != l.id || !r.At.Equal(at) || r.SignatureID != request:
			l.wrong = "its columns are not what it says"
		}
		l.raw = raw
		return l, nil
	})
}

func (e *esignature) publicKey() (string, error) {
	der, err := x509.MarshalPKIXPublicKey(e.SigningKey().Public())
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), err
}

type govStatus struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// auditEntry is a line as GovStack's API has it, and which signature it is of.
type auditEntry struct {
	SignatureID        string    `json:"signatureId"`
	SignatureType      string    `json:"signatureType"`
	Signature          string    `json:"signature,omitempty"`
	Certificate        string    `json:"certificate,omitempty"`
	ResponseTimestamp  time.Time `json:"responseTimestamp"`
	SignatureTimestamp string    `json:"signatureTimestamp,omitempty"`
	Status             govStatus `json:"status"`
}

const mostLines = 1000

// auditLog gives a person their own signatures, and an auditor everybody's.
func (e *esignature) auditLog(w http.ResponseWriter, r *http.Request) {
	permission := permAudit
	if r.Header.Get(headerToken) != "" {
		permission = permCertificates
	}
	e.For(permission, func(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
		start, end := time.Unix(0, 0), time.Now().Add(time.Hour)
		for name, at := range map[string]*time.Time{"start": &start, "end": &end} {
			raw := r.URL.Query().Get(name)
			if raw == "" {
				continue
			}
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				if t, err = time.Parse(time.DateOnly, raw); err == nil && name == "end" {
					t = t.AddDate(0, 0, 1) // all of that day
				}
			}
			if err != nil {
				invalid(w, name+" is a date, or a time in ISO 8601")
				return
			}
			*at = t
		}
		var person []byte
		if permission == permCertificates {
			individual, ok := e.whose(w, r)
			if !ok {
				return
			}
			person = e.print(individual)
		} else if err := pgx.BeginFunc(r.Context(), e.DB(), func(tx pgx.Tx) error {
			return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: "log.read", Target: "log",
				Detail: map[string]any{"start": start, "end": end}})
		}); err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		found, err := e.lines(r.Context(), `at >= $1 AND at < $2 AND ($3::bytea IS NULL OR person_print = $3) AND request_id <> '' ORDER BY id DESC LIMIT $4`,
			start, end, person, mostLines)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		out := []auditEntry{}
		for _, l := range found {
			var got record
			if l.wrong != "" || json.Unmarshal(l.raw, &got) != nil {
				blocksdk.Broken(w, r, errors.New("line "+strconv.FormatInt(l.id, 10)+" of the log was changed: "+l.wrong))
				return
			}
			if got.Action == kindCertificate {
				continue
			}
			out = append(out, auditEntry{got.SignatureID, got.SignatureType, optional(got.Signature), got.Certificate, got.At, optional(got.Stamp), said(got.Status, got.Message)})
		}
		blocksdk.Answer(w, http.StatusOK, out)
	})(w, r)
}

func optional(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	return b64(raw)
}

// said is a request's end in GovStack's words.
func said(status, message string) govStatus {
	if status == "signed" {
		return govStatus{"OK", "Signature generated successfully"}
	}
	return govStatus{"ERROR", message}
}

// auditProof is one signature's line, for somebody who has only this block's
// public key to check it with.
func (e *esignature) auditProof(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	id := chi.URLParam(r, "signatureId")
	found, err := e.lines(r.Context(), `request_id = $1 AND request_id <> ''`, id)
	if err == nil && len(found) == 0 {
		missing(w, "signature in the log")
		return
	}
	var public string
	if err == nil {
		public, err = e.publicKey()
	}
	if err == nil {
		err = pgx.BeginFunc(r.Context(), e.DB(), func(tx pgx.Tx) error {
			return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: "proof.read", Target: "signature:" + id})
		})
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if found[0].wrong != "" {
		blocksdk.Fail(w, http.StatusConflict, "CHANGED", "this line of the log was changed: "+found[0].wrong)
		return
	}
	// The record as text: its hash is of these very bytes.
	blocksdk.Answer(w, http.StatusOK, map[string]any{"record": string(found[0].raw), "previousHash": found[0].previous, "hash": found[0].hash,
		"signature": found[0].signature, "publicKey": public})
}

type head struct {
	ID   int64  `json:"id"`
	Hash string `json:"hash"`
}

type wrongLine struct {
	ID     int64  `json:"id"`
	Reason string `json:"reason"`
}

// auditChain checks a part of the log, from the line after the given. Nobody can
// change, take out or put in one without its showing here, but the newest could
// be cut off: an auditor keeps the head and asks next time from there.
func (e *esignature) auditChain(w http.ResponseWriter, r *http.Request, _ blocksdk.Client) {
	q := r.URL.Query()
	var after int64
	if raw := q.Get("after"); raw != "" {
		var err error
		if after, err = strconv.ParseInt(raw, 10, 64); err != nil || after < 0 {
			invalid(w, "after is the number of a line")
			return
		}
	}
	previous := head{ID: after}
	if after > 0 {
		found, err := e.lines(r.Context(), `id = $1`, after)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		if len(found) == 0 {
			blocksdk.Answer(w, http.StatusOK, map[string]any{"valid": false, "checked": 0, "more": false, "head": previous, "wrong": []wrongLine{{after, "it is gone"}}})
			return
		}
		previous.Hash = found[0].hash
		if kept := q.Get("hash"); kept != "" && kept != previous.Hash {
			blocksdk.Answer(w, http.StatusOK, map[string]any{"valid": false, "checked": 0, "more": false, "head": previous, "wrong": []wrongLine{{after, "its hash is not the one that was kept"}}})
			return
		}
	}
	found, err := e.lines(r.Context(), `id > $1 ORDER BY id LIMIT $2`, after, mostLines)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	wrong := []wrongLine{}
	for _, l := range found {
		switch {
		case l.wrong != "":
			wrong = append(wrong, wrongLine{l.id, l.wrong})
		case l.id != previous.ID+1 || l.previous != previous.Hash:
			wrong = append(wrong, wrongLine{l.id, "it does not follow the line before it"})
		}
		previous = head{l.id, l.hash}
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"valid": len(wrong) == 0, "checked": len(found), "more": len(found) == mostLines, "head": previous, "wrong": wrong})
}
