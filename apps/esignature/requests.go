package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"sync"
	"time"

	"github.com/gerege-systems/eid-mongolia-sdk-go"
	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	kindDocument    = "document"
	kindHash        = "hash"
	kindCertificate = "certificate"

	withDevice = "SCD"
	oneTime    = "ONETIME"

	// A person's phone rings at most this often in ten minutes for what they do
	// not sign: somebody who is asked again and again ends by saying yes.
	asksInTenMinutes = 5
	// finishWithin is how long the time stamp and the authority's answers are
	// tried for, once a person has signed. Their signature is not lost to an
	// outage of a day.
	finishWithin = 24 * time.Hour
	together     = 64
)

var (
	errAskedTooOften = errors.New("this person was asked too often in the last ten minutes")
	errNonceUsed     = errors.New("this nonce was used before")
)

// order is what a request is for. The database has it encrypted.
type order struct {
	Individual string            `json:"individual"`
	Text       string            `json:"text"` // on the phone
	Title      string            `json:"title"`
	Format     string            `json:"format,omitempty"`
	Hash       []byte            `json:"hash,omitempty"`
	HashType   string            `json:"hashType,omitempty"`
	State      string            `json:"state,omitempty"`
	Callback   string            `json:"callback,omitempty"`
	Language   string            `json:"language,omitempty"`
	Reason     string            `json:"reason,omitempty"`
	Visible    *pades.Appearance `json:"visible,omitempty"`
	Pseudonym  string            `json:"pseudonym,omitempty"`
	Contact    *contact          `json:"contact,omitempty"`
}

// progress is where the signing has got to.
type progress struct {
	Provider  []byte  `json:"provider"`
	Holder    *holder `json:"holder,omitempty"`
	Signature []byte  `json:"signature,omitempty"`
}

// result is a signature, as clients get it.
type result struct {
	Signature   []byte    `json:"signature"`
	Certificate []byte    `json:"certificate"`
	Stamp       []byte    `json:"stamp"`
	At          time.Time `json:"at"`
}

type request struct {
	id, client, clientName string
	kind, signatureType    string
	status, step           string
	code, message, nonce   string
	tries                  int
	expires, created       time.Time
	finished               *time.Time
	certificateID          string
	orderSealed, state     []byte
	unasked                bool // the phone is left alone, which nobody is told
	order                  order
}

const requestColumns = `id, client_id::text, client_name, kind, signature_type, status, step, code, message, nonce, tries, expires_at, created_at, finished_at,
	coalesce(certificate_id, ''), order_sealed, state_sealed`

func (e *esignature) scan(row pgx.CollectableRow) (*request, error) {
	var q request
	if err := row.Scan(&q.id, &q.client, &q.clientName, &q.kind, &q.signatureType, &q.status, &q.step, &q.code, &q.message, &q.nonce, &q.tries,
		&q.expires, &q.created, &q.finished, &q.certificateID, &q.orderSealed, &q.state); err != nil {
		return nil, err
	}
	return &q, e.openJSON(q.orderSealed, "order:"+q.id, &q.order)
}

// requestBy finds one by an SQL condition; nil when there is none.
func (e *esignature) requestBy(ctx context.Context, where string, args ...any) (*request, error) {
	rows, err := e.DB().Query(ctx, `SELECT `+requestColumns+` FROM requests WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	q, err := pgx.CollectOneRow(rows, e.scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return q, err
}

func (e *esignature) sealJSON(v any, about string) ([]byte, error) {
	raw, err := json.Marshal(v)
	return e.Seal(raw, about), err
}

func (e *esignature) openJSON(sealed []byte, about string, dst any) error {
	raw, err := e.Open(sealed, about)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

// print finds a person, and nobody can tell from it who it is.
func (e *esignature) print(individual string) []byte {
	return e.Fingerprint([]byte("national\x00" + individual))
}

// start asks the person's phone, and keeps what was asked. known is a
// certificate they registered; without it the phone is first asked which one. A
// request for nobody, whose pseudonym is not known, looks like one that is not
// answered.
func (e *esignature) start(ctx context.Context, c blocksdk.Client, q *request, known *holder, document []byte) error {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails
	q.id, q.client, q.clientName, q.status = hex.EncodeToString(raw), c.ID, c.Name, "waiting"
	// As eidmongolia.mn has them, for a request that is nobody's. The code is not
	// made of the id, which the page is told too.
	n, _ := rand.Int(rand.Reader, big.NewInt(100000)) // never fails
	q.code, q.expires, q.created = fmt.Sprintf("%05d", n), time.Now().Add(eid.DefaultSignSessionTTL), time.Now().UTC()
	// It is written down before the phone rings, so that many at once are no way
	// around the limit. Until the phone has, it is nobody's, and just runs out if
	// the block stops here.
	q.step = "nobody"
	q.unasked = q.unasked || q.order.Individual == ""
	if err := e.reserve(ctx, c, q); err != nil || q.unasked {
		return err
	}
	// Whoever asked may go away, and the phone rings all the same.
	ctx = context.WithoutCancel(ctx)
	b, work, step := begun{}, document, "choose"
	var err error
	if known == nil {
		b, err = e.provider.choose(ctx, q.order.Individual)
	} else {
		step = "sign"
		b, work, err = e.ask(ctx, q, *known, document)
	}
	if err != nil {
		// Nobody was asked, so it does not count, and the nonce is free again.
		_, gone := e.DB().Exec(ctx, `DELETE FROM requests WHERE id = $1`, q.id)
		return errors.Join(err, gone)
	}
	state, err := e.sealJSON(progress{Provider: b.state, Holder: known}, "state:"+q.id)
	if err != nil {
		return err
	}
	q.step, q.code, q.expires = step, b.code, b.expires
	return pgx.BeginFunc(ctx, e.DB(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE requests SET step = $2, code = $3, state_sealed = $4, work_sealed = $5, expires_at = $6, next_at = now() WHERE id = $1`,
			q.id, q.step, q.code, state, e.sealed(work, "work:"+q.id), q.expires); err != nil {
			return err
		}
		return audited(ctx, tx, c, q)
	})
}

// reserve writes a request down, unless its nonce was used or the person was
// asked too often.
func (e *esignature) reserve(ctx context.Context, c blocksdk.Client, q *request) error {
	order, err := e.sealJSON(q.order, "order:"+q.id)
	if err != nil {
		return err
	}
	state, err := e.sealJSON(progress{}, "state:"+q.id)
	if err != nil {
		return err
	}
	person := e.print(first(q.order.Individual, "nobody "+q.order.Pseudonym))
	err = pgx.BeginFunc(ctx, e.DB(), func(tx pgx.Tx) error {
		// One at a time for a person: each sees the asks before it.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(encode($1, 'hex'), 0))`, person); err != nil {
			return err
		}
		var used bool
		var asked int
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM requests WHERE client_id = $1 AND nonce = $2 AND nonce <> '' AND status IN ('waiting', 'signed')),
			(SELECT count(*) FROM requests WHERE person_print = $3 AND status <> 'signed' AND created_at > now() - interval '10 minutes')`,
			c.ID, q.nonce, person).Scan(&used, &asked); err != nil {
			return err
		}
		if used {
			return errNonceUsed
		}
		if asked >= asksInTenMinutes {
			return errAskedTooOften
		}
		if _, err := tx.Exec(ctx, `INSERT INTO requests (id, client_id, client_name, kind, signature_type, person_print, step, code, nonce, order_sealed, state_sealed, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			q.id, q.client, q.clientName, q.kind, q.signatureType, person, q.step, q.code, q.nonce, order, state, q.expires); err != nil {
			return err
		}
		if !q.unasked {
			return nil // it is audited once it was made
		}
		return audited(ctx, tx, c, q)
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "requests_nonce" {
		return errNonceUsed
	}
	return err
}

func audited(ctx context.Context, tx pgx.Tx, c blocksdk.Client, q *request) error {
	return blocksdk.Audit(ctx, tx, blocksdk.Entry{Actor: c.Actor(), Action: q.kind + ".request", Target: "signature:" + q.id})
}

func (e *esignature) sealed(plain []byte, about string) []byte {
	if plain == nil {
		return nil
	}
	return e.Seal(plain, about)
}

// ask has the phone sign. A document is first prepared around the certificate,
// so what comes back is the work that is left on it.
func (e *esignature) ask(ctx context.Context, q *request, h holder, document []byte) (begun, []byte, error) {
	if q.kind == kindHash {
		b, err := e.provider.ask(ctx, h, q.order.Hash, hashTypes[q.order.HashType], q.order.Text, q.order.Title)
		return b, nil, err
	}
	ready, err := pades.Prepare(document, pades.PrepareOptions{SignerCert: h.Certificate, Chain: e.provider.trust().chainDER, VerifyPage: true,
		FileName: q.order.Title, Reason: q.order.Reason, Lang: q.order.Language, Appearance: q.order.Visible})
	if err != nil {
		return begun{}, nil, err
	}
	b, err := e.provider.ask(ctx, h, ready.DTBS, crypto.SHA256, q.order.Text, q.order.Title)
	return b, ready.State, err
}

// due takes the requests in these steps whose time has come, so that no other
// copy of the block does. A copy that stops in the middle leaves them for a
// later try.
func (e *esignature) due(ctx context.Context, do func(context.Context, *request) error, steps ...string) error {
	rows, err := e.DB().Query(ctx, `UPDATE requests SET next_at = now() + interval '3 minutes' WHERE id IN (
			SELECT id FROM requests WHERE status = 'waiting' AND next_at <= now() AND step = ANY ($1) ORDER BY next_at LIMIT $2 FOR UPDATE SKIP LOCKED)
		RETURNING `+requestColumns, steps, together)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, e.scan)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, q := range all {
		wg.Go(func() {
			if err := do(ctx, q); err != nil {
				slog.ErrorContext(ctx, "a signature waits; it is tried again", "signature", q.id, "step", q.step, "error", err)
				if err := e.later(ctx, q); err != nil {
					slog.ErrorContext(ctx, "the next try could not be written down; it comes in three minutes", "signature", q.id, "error", err)
				}
			}
		})
	}
	wg.Wait()
	return nil
}

// later tries again after 2, 4, 8 … seconds, up to ten minutes.
func (e *esignature) later(ctx context.Context, q *request) error {
	if time.Now().After(q.expires) {
		return e.end(ctx, q, "failed", "it could not be finished in time", nil, nil)
	}
	wait := min(time.Second<<min(q.tries+1, 10), 10*time.Minute)
	if q.step != "finish" {
		wait = min(wait, 10*time.Second) // a person is waiting
	}
	_, err := e.DB().Exec(ctx, `UPDATE requests SET tries = tries + 1, next_at = now() + make_interval(secs => $2) WHERE id = $1`, q.id, wait.Seconds())
	return err
}

// follow looks what the phones have answered.
func (e *esignature) follow(ctx context.Context) error {
	return e.due(ctx, e.advance, "choose", "sign", "nobody")
}

func (e *esignature) advance(ctx context.Context, q *request) error {
	got := waiting
	var err error
	var p progress
	var h *holder
	if err := e.openJSON(q.state, "state:"+q.id, &p); err != nil {
		return err
	}
	switch q.step {
	case "choose":
		got, h, err = e.provider.chosen(ctx, p.Provider)
	case "sign":
		got, p.Signature, err = e.provider.signed(ctx, p.Provider)
	}
	if err != nil {
		return err
	}
	if got == waiting && time.Now().After(q.expires) {
		got = expired
	}
	switch got {
	case refused:
		return e.end(ctx, q, "refused", "the person did not sign", nil, nil)
	case expired:
		return e.end(ctx, q, "expired", "the person did not answer in time", nil, nil)
	case waiting:
		_, err := e.DB().Exec(ctx, `UPDATE requests SET next_at = now() + interval '1 second' WHERE id = $1`, q.id)
		return err
	}
	if q.step == "sign" {
		return e.next(ctx, q, "finish", q.code, p, nil, time.Now().Add(finishWithin))
	}
	// The one whose phone it was has to be the one who was asked.
	certificate, err := x509.ParseCertificate(h.Certificate)
	if err != nil {
		return err
	}
	if id, err := e.provider.trust().person(certificate, time.Now()); err != nil || id != q.order.Individual {
		slog.WarnContext(ctx, "somebody else's certificate came than was asked for", "signature", q.id, "log_type", "security")
		return e.end(ctx, q, "refused", "the certificate is not the person's", nil, nil)
	}
	p.Holder = h
	if q.kind == kindCertificate {
		return e.next(ctx, q, "finish", q.code, p, nil, time.Now().Add(finishWithin))
	}
	why, err := e.endedHere(ctx, q, h)
	if err != nil {
		return err
	}
	if why != "" {
		return e.end(ctx, q, "failed", why, nil, nil)
	}
	if !q.fits(h) {
		return e.end(ctx, q, "failed", "this person's key signs only SHA2-256", nil, nil)
	}
	document, err := e.work(ctx, q)
	if err != nil {
		return err
	}
	b, work, err := e.ask(ctx, q, *h, document)
	if code := pades.ErrorCode(err); code != "" {
		return e.end(ctx, q, "failed", "the document cannot be signed: "+code, nil, nil)
	}
	if errors.Is(err, errNoCertificate) {
		return e.end(ctx, q, "failed", err.Error(), nil, nil)
	}
	if err != nil {
		return err
	}
	p.Provider = b.state
	return e.next(ctx, q, "sign", b.code, p, work, b.expires)
}

func (e *esignature) work(ctx context.Context, q *request) ([]byte, error) {
	var sealed []byte
	if err := e.DB().QueryRow(ctx, `SELECT work_sealed FROM requests WHERE id = $1`, q.id).Scan(&sealed); err != nil || sealed == nil {
		return nil, err
	}
	return e.Open(sealed, "work:"+q.id)
}

func (e *esignature) next(ctx context.Context, q *request, step, code string, p progress, work []byte, expires time.Time) error {
	// Whoever stops the block now would have the person asked once more.
	ctx = context.WithoutCancel(ctx)
	state, err := e.sealJSON(p, "state:"+q.id)
	if err != nil {
		return err
	}
	_, err = e.DB().Exec(ctx, `UPDATE requests SET step = $2, code = $3, state_sealed = $4, work_sealed = coalesce($5, work_sealed), expires_at = $6, tries = 0, next_at = now()
		WHERE id = $1 AND status = 'waiting'`, q.id, step, code, state, e.sealed(work, "work:"+q.id), expires)
	return err
}

// finishDue makes signed documents and time stamps of what people have signed.
func (e *esignature) finishDue(ctx context.Context) error { return e.due(ctx, e.finish, "finish") }

func (e *esignature) finish(ctx context.Context, q *request) error {
	var p progress
	if err := e.openJSON(q.state, "state:"+q.id, &p); err != nil {
		return err
	}
	certificate, err := x509.ParseCertificate(p.Holder.Certificate)
	if err != nil {
		return err
	}
	if q.kind != kindCertificate { // of which keepCertificate finds it
		// Once more: the person may have ended it while the phone waited.
		why, err := e.endedHere(ctx, q, p.Holder)
		if err != nil {
			return err
		}
		if why != "" {
			return e.end(ctx, q, "failed", why, nil, nil)
		}
	}
	if q.kind != kindDocument { // for documents the SDK asks
		over, err := e.provider.revoked(ctx, certificate)
		if err != nil {
			return err
		}
		if over {
			return e.end(ctx, q, "failed", errRevoked.Error(), nil, nil)
		}
	}
	trust := e.provider.trust()
	r := result{Signature: p.Signature, Certificate: p.Holder.Certificate, At: time.Now().UTC()}
	switch q.kind {
	case kindCertificate:
		return e.keepCertificate(ctx, q, *p.Holder)
	case kindHash:
		if r.Stamp, err = trust.stamp(ctx, inFormat(q.order.Format, p.Signature, certificate.PublicKey)); err != nil {
			return err
		}
		return e.end(ctx, q, "signed", "", &r, nil)
	}
	work, err := e.work(ctx, q)
	if err != nil {
		return err
	}
	done, err := pades.Complete(ctx, work, p.Signature, pades.CompleteOptions{HTTPClient: trust.http, TSAURL: trust.tsa, Roots: trust.rootsDER, LTVRetries: new(int)})
	switch code := pades.ErrorCode(err); {
	case errors.Is(err, pades.ErrCertificateRevoked):
		return e.end(ctx, q, "failed", errRevoked.Error(), nil, nil)
	case code == pades.CodeTSAUnavailable || code == pades.CodeLTVUnavailable:
		return err
	case err != nil:
		slog.ErrorContext(ctx, "a signed document could not be made", "signature", q.id, "error", err)
		return e.end(ctx, q, "failed", "the signed document could not be made: "+code, nil, nil)
	}
	if err := e.provider.register(ctx, done, p.Provider); err != nil {
		return err
	}
	return e.end(ctx, q, "signed", "", &r, done.PDF)
}

// end writes what came of a request, everywhere it has to be known.
func (e *esignature) end(ctx context.Context, q *request, status, message string, r *result, file []byte) error {
	return pgx.BeginFunc(context.WithoutCancel(ctx), e.DB(), func(tx pgx.Tx) error {
		return e.endIn(ctx, tx, q, status, message, r, file)
	})
}

func (e *esignature) endIn(ctx context.Context, tx pgx.Tx, q *request, status, message string, r *result, file []byte) error {
	var kept []byte
	if r != nil {
		var err error
		if kept, err = e.sealJSON(r, "result:"+q.id); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE requests SET status = $2, message = $3, result_sealed = $4, file_sealed = $5, certificate_id = nullif($6, ''),
		state_sealed = NULL, work_sealed = NULL, finished_at = now() WHERE id = $1 AND status = 'waiting'`,
		q.id, status, message, kept, e.sealed(file, "file:"+q.id), q.certificateID)
	if err != nil || tag.RowsAffected() == 0 || q.step == "nobody" {
		return err
	}
	line := record{Action: q.kind, SignatureID: q.id, Client: q.clientName, SignatureType: q.signatureType, CertificateID: q.certificateID, HashType: q.order.HashType,
		Hash: q.order.Hash, Status: status, Message: message}
	if q.kind == kindDocument && file != nil {
		h := crypto.SHA256.New()
		h.Write(file)
		line.HashType, line.Hash = "SHA2-256", h.Sum(nil)
	}
	if r != nil {
		line.Signature, line.Stamp = r.Signature, r.Stamp
		if r.Certificate != nil {
			line.Certificate = pemOf(r.Certificate)
		}
	}
	if err := e.write(ctx, tx, q.order.Individual, line); err != nil {
		return err
	}
	event := eventSigned
	if status != "signed" {
		event = eventNotSigned
	}
	if err := e.Publish(ctx, tx, q.client, event, map[string]string{"signatureId": q.id, "kind": q.kind, "status": status, "message": message}); err != nil {
		return err
	}
	return e.notify(ctx, tx, q, status)
}

// resultOf is a request's signature; nil when it has none.
func (e *esignature) resultOf(ctx context.Context, id string) (*result, error) {
	var sealed []byte
	if err := e.DB().QueryRow(ctx, `SELECT result_sealed FROM requests WHERE id = $1`, id).Scan(&sealed); err != nil || sealed == nil {
		return nil, err
	}
	var r result
	return &r, e.openJSON(sealed, "result:"+id, &r)
}

// waitFor gives a request that has ended, or as it is when the caller's patience
// does: less than the minute in which this block has to answer.
func (e *esignature) waitFor(ctx context.Context, id string) (*request, error) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	for {
		q, err := e.requestBy(context.WithoutCancel(ctx), `id = $1`, id)
		if err != nil || q == nil || q.status != "waiting" {
			return q, err
		}
		select {
		case <-ctx.Done():
			return q, nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func b64(raw []byte) string { return base64.StdEncoding.EncodeToString(raw) }
