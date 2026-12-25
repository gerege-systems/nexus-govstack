package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// headerToken carries the access token that the Identity block gave a service
// for the person who is there.
const headerToken = "X-GovStack-AuthenticationToken"

// whose asks the Identity block whose the token is, and answers the request
// when it is nobody's.
func (e *esignature) whose(w http.ResponseWriter, r *http.Request) (string, bool) {
	refuse := func(why string) (string, bool) {
		blocksdk.Fail(w, http.StatusUnauthorized, "NOT_AUTHENTICATED", why)
		return "", false
	}
	token := r.Header.Get(headerToken)
	if token == "" {
		return refuse(headerToken + " has to be an access token of the Identity block")
	}
	if !e.identity.set() {
		blocksdk.Fail(w, http.StatusServiceUnavailable, "NO_IDENTITY", "this block was not given an Identity block to check the token at")
		return "", false
	}
	var who struct {
		Active     bool   `json:"active"`
		Individual string `json:"individual_id"`
		Scope      string `json:"scope"`
	}
	status, err := e.identity.call(r.Context(), "/oauth/introspect", "application/x-www-form-urlencoded", url.Values{"token": {token}}.Encode(), &who)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("the Identity block answered %d", status)
	}
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
		return "", false
	case !who.Active:
		return refuse("the token is not known, or has run out")
	case !slices.Contains(strings.Fields(who.Scope), "esignature"), !e.provider.knows(who.Individual):
		return refuse("the person did not agree to the scope esignature when they signed in")
	}
	return who.Individual, true
}

// call posts to another block. dst may be nil.
func (n neighbour) call(ctx context.Context, path, kind, body string, dst any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url+path, strings.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", kind)
	req.Header.Set("Authorization", "Bearer "+n.key)
	res, err := n.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err == nil && dst != nil && res.StatusCode == http.StatusOK {
		err = json.Unmarshal(raw, dst)
	}
	return res.StatusCode, err
}

var pseudonymForm = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{3,39}$`)

func tidy(pseudonym string) string { return strings.ToLower(strings.TrimSpace(pseudonym)) }

// signer is a person with a pseudonym, and the certificate they sign with.
type signer struct {
	individual string
	holder     *holder
}

// signerBy finds a person by their pseudonym, or by their number; nil when they
// have registered no certificate that is still good here.
func (e *esignature) signerBy(ctx context.Context, where string, arg any) (*signer, error) {
	var person, id string
	var national, sealed []byte
	err := e.DB().QueryRow(ctx, `SELECT p.id::text, p.national_sealed, c.id, c.sealed FROM people p JOIN certificates c ON c.person_id = p.id
		WHERE p.`+where+` = $1 AND c.status = 'ACTIVE' ORDER BY c.created_at DESC LIMIT 1`, arg).Scan(&person, &national, &id, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	individual, err := e.Open(national, "person:"+person)
	if err != nil {
		return nil, err
	}
	s := signer{individual: string(individual), holder: &holder{}}
	if err := e.openJSON(sealed, "certificate:"+id, s.holder); err != nil {
		return nil, err
	}
	c, err := x509.ParseCertificate(s.holder.Certificate)
	if err != nil || time.Now().After(c.NotAfter) {
		return nil, err
	}
	return &s, nil
}

type certificateAnswer struct {
	CertificateID     string     `json:"certificateId,omitempty"`
	Pseudonym         string     `json:"pseudonym,omitempty"`
	Certificate       string     `json:"certificate,omitempty"`
	ResponseTimestamp *time.Time `json:"responseTimestamp,omitempty"`
	Status            govStatus  `json:"status"`
}

func now() *time.Time {
	t := time.Now().UTC().Truncate(time.Second)
	return &t
}

// createCertificate registers the certificate that a person has on their phone,
// under a name of their choosing.
func (e *esignature) createCertificate(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		CSR              string   `json:"CSR"`
		SCDType          string   `json:"SCDType"`
		SCDRemoteID      string   `json:"SCDRemoteId"`
		SCDKeyID         float64  `json:"SCDKeyId"`
		Pseodonym        string   `json:"pseodonym"` // so in GovStack's schema
		Pseudonym        string   `json:"pseudonym"` // and so in its example
		RequestTimestamp string   `json:"requestTimestamp"`
		Notify           *contact `json:"notify"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	individual, ok := e.whose(w, r)
	if !ok {
		return
	}
	pseudonym := tidy(body.Pseudonym + body.Pseodonym)
	switch {
	case body.CSR != "":
		blocksdk.Fail(w, http.StatusUnprocessableEntity, "NO_CSR", "the person's application made its keys at the national authority already, so there is nothing to certify: leave CSR out")
		return
	case pseudonym != "" && !pseudonymForm.MatchString(pseudonym):
		invalid(w, "a pseudonym has 4 to 40 Latin letters, digits, dots, hyphens and underscores, and starts with a letter or digit")
		return
	case !e.reachable(w, body.Notify):
		return
	}
	if taken, err := e.takenByOther(r.Context(), e.DB(), pseudonym, individual); err != nil {
		blocksdk.Broken(w, r, err)
		return
	} else if taken {
		blocksdk.Answer(w, http.StatusOK, certificateAnswer{ResponseTimestamp: now(), Status: govStatus{"ERROR", errTaken.Error()}})
		return
	}
	q := &request{kind: kindCertificate, signatureType: withDevice, order: order{Individual: individual, Pseudonym: pseudonym, Contact: body.Notify}}
	if err := e.start(r.Context(), c, q, nil, nil); err != nil {
		e.refuse(w, r, err)
		return
	}
	q, err := e.waitFor(r.Context(), q.id)
	if err != nil || q == nil {
		blocksdk.Broken(w, r, errors.Join(errors.New("the request is gone"), err))
		return
	}
	a := certificateAnswer{ResponseTimestamp: now(), Status: govStatus{"ERROR", q.message}}
	if q.status == "waiting" {
		a.Status.Message = "the person has not answered on their phone yet; ask for the list of certificates later"
	}
	if q.status == "signed" {
		a.CertificateID, a.Status = q.certificateID, govStatus{"OK", "Certificate registered successfully"}
		err = e.DB().QueryRow(r.Context(), `SELECT p.pseudonym FROM certificates c JOIN people p ON p.id = c.person_id WHERE c.id = $1`, q.certificateID).Scan(&a.Pseudonym)
		var got *result
		if err == nil {
			got, err = e.resultOf(r.Context(), q.id)
		}
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		a.Certificate = pemOf(got.Certificate)
	}
	blocksdk.Answer(w, http.StatusOK, a)
}

var errTaken = errors.New("somebody else has this pseudonym")

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// takenByOther counts the pseudonyms that others gave up, too: whoever still
// knows one of them means the person who had it.
func (e *esignature) takenByOther(ctx context.Context, db querier, pseudonym, individual string) (bool, error) {
	var taken bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT FROM people WHERE pseudonym = $1 AND national_print <> $2)
		OR EXISTS (SELECT FROM given_up g JOIN people p ON p.id = g.person_id WHERE g.pseudonym = $1 AND p.national_print <> $2)`, pseudonym, e.print(individual)).Scan(&taken)
	return taken, err
}

// keepCertificate is the end of a registration.
func (e *esignature) keepCertificate(ctx context.Context, q *request, h holder) error {
	h.Choice = "" // it was for what followed at once
	raw := make([]byte, 40)
	_, _ = rand.Read(raw) // never fails
	id, pseudonym := hex.EncodeToString(raw[:32]), q.order.Pseudonym
	made := "u-" + hex.EncodeToString(raw[32:])
	err := pgx.BeginFunc(context.WithoutCancel(ctx), e.DB(), func(tx pgx.Tx) error {
		var person string
		if err := tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&person); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO people (id, national_print, national_sealed, pseudonym) VALUES ($1, $2, $3, $4) ON CONFLICT (national_print) DO NOTHING`,
			person, e.print(q.order.Individual), e.Seal([]byte(q.order.Individual), "person:"+person), first(pseudonym, made)); err != nil {
			return err
		}
		var before string
		if err := tx.QueryRow(ctx, `SELECT id::text, pseudonym FROM people WHERE national_print = $1 FOR UPDATE`, e.print(q.order.Individual)).Scan(&person, &before); err != nil {
			return err
		}
		if pseudonym != "" && pseudonym != before {
			if _, err := tx.Exec(ctx, `UPDATE people SET pseudonym = $2 WHERE id = $1`, person, pseudonym); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO given_up (pseudonym, person_id) VALUES ($1, $2) ON CONFLICT (pseudonym) DO NOTHING`, before, person); err != nil {
				return err
			}
		}
		// Now that the name is held, nobody can give it up meanwhile.
		if taken, err := e.takenByOther(ctx, tx, pseudonym, q.order.Individual); err != nil {
			return err
		} else if taken {
			return errTaken
		}
		if q.order.Contact != nil {
			sealed, err := e.sealJSON(q.order.Contact, "contact:"+person)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE people SET contact_sealed = $2 WHERE id = $1`, person, sealed); err != nil {
				return err
			}
		}
		sealed, err := e.sealJSON(h, "certificate:"+id)
		if err != nil {
			return err
		}
		print := sha256.Sum256(h.Certificate)
		tag, err := tx.Exec(ctx, `INSERT INTO certificates (id, person_id, print, sealed) VALUES ($1, $2, $3, $4) ON CONFLICT (person_id, print) DO NOTHING`,
			id, person, print[:], sealed)
		if err == nil && tag.RowsAffected() == 0 {
			// It was registered before. One that was ended here stays so.
			var status string
			err = tx.QueryRow(ctx, `SELECT id, status FROM certificates WHERE person_id = $1 AND print = $2`, person, print[:]).Scan(&id, &status)
			if err == nil && status != "ACTIVE" {
				return e.endIn(ctx, tx, q, "failed", ended(status), nil, nil)
			}
		}
		if err != nil {
			return err
		}
		q.certificateID = id
		return e.endIn(ctx, tx, q, "signed", "", &result{Certificate: h.Certificate, At: time.Now().UTC()}, nil)
	})
	var pg *pgconn.PgError
	if errors.Is(err, errTaken) || errors.As(err, &pg) && pg.ConstraintName == "people_pseudonym_key" {
		return e.end(ctx, q, "failed", errTaken.Error(), nil, nil)
	}
	return err
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// endedHere says why a certificate may not sign, when the person suspended or
// revoked it in this block. One that was never registered here may.
func (e *esignature) endedHere(ctx context.Context, q *request, h *holder) (string, error) {
	print := sha256.Sum256(h.Certificate)
	var status string
	err := e.DB().QueryRow(ctx, `SELECT c.status FROM certificates c JOIN people p ON p.id = c.person_id WHERE p.national_print = $1 AND c.print = $2`,
		e.print(q.order.Individual), print[:]).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && status == "ACTIVE" {
		return "", nil
	}
	return ended(status), err
}

func ended(status string) string { return "this certificate was " + strings.ToLower(status) + " here" }

type kept struct {
	id, status, reason string
	certificate        *x509.Certificate
}

func (e *esignature) certificatesOf(ctx context.Context, individual string) ([]kept, error) {
	rows, err := e.DB().Query(ctx, `SELECT c.id, c.status, c.reason, c.sealed FROM certificates c JOIN people p ON p.id = c.person_id
		WHERE p.national_print = $1 ORDER BY c.created_at DESC`, e.print(individual))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (kept, error) {
		var k kept
		var sealed []byte
		if err := row.Scan(&k.id, &k.status, &k.reason, &sealed); err != nil {
			return k, err
		}
		var h holder
		if err := e.openJSON(sealed, "certificate:"+k.id, &h); err != nil {
			return k, err
		}
		var err error
		k.certificate, err = x509.ParseCertificate(h.Certificate)
		return k, err
	})
}

// state is what a certificate is now: by its dates, by this block, and by the
// authority.
func (e *esignature) state(ctx context.Context, k kept) govStatus {
	switch {
	case k.status == "REVOKED":
		return govStatus{"REVOKED", "Revoked here: " + k.reason}
	case time.Now().After(k.certificate.NotAfter):
		return govStatus{"EXPIRED", "Certificate expired on " + k.certificate.NotAfter.UTC().Format(time.DateOnly)}
	}
	over, err := e.provider.revoked(ctx, k.certificate)
	switch {
	case over:
		return govStatus{"REVOKED", "Revoked by the authority that issued it"}
	case k.status == "SUSPENDED":
		return govStatus{"SUSPENDED", "Suspended here: " + k.reason}
	case err != nil:
		slog.ErrorContext(ctx, "nobody says whether a certificate was revoked", "error", err)
		return govStatus{"ERROR", "The authority does not answer whether it was revoked"}
	}
	return govStatus{"ACTIVE", "Certificate active"}
}

func (e *esignature) listCertificates(w http.ResponseWriter, r *http.Request, _ blocksdk.Client) {
	filter := r.URL.Query().Get("filter")
	want, ok := map[string]string{"": "", "ALL": "", "ACTIVATED": "ACTIVE", "EXPIRED": "EXPIRED", "REVOKED": "REVOKED", "SUSPENDED": "SUSPENDED"}[filter]
	if !ok {
		invalid(w, "filter is ALL, ACTIVATED, EXPIRED, REVOKED or SUSPENDED")
		return
	}
	individual, ok := e.whose(w, r)
	if !ok {
		return
	}
	all, err := e.certificatesOf(r.Context(), individual)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	out := []certificateAnswer{}
	for _, k := range all {
		if s := e.state(r.Context(), k); want == "" || s.Code == want {
			out = append(out, certificateAnswer{CertificateID: k.id, Certificate: pemOf(k.certificate.Raw), Status: s})
		}
	}
	blocksdk.Answer(w, http.StatusOK, out)
}

// updateCertificate has this block stop using a certificate, or use it again.
// The authority's own word on it is changed in the person's application only.
func (e *esignature) updateCertificate(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		RequestTimestamp string    `json:"requestTimestamp"`
		Status           govStatus `json:"status"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	change, ok := map[string]struct {
		to, said string
		from     []string
	}{
		"ACTIVATE": {"ACTIVE", "ACTIVATED", []string{"SUSPENDED"}},
		"SUSPEND":  {"SUSPENDED", "SUSPENDED", []string{"ACTIVE"}},
		"REVOKE":   {"REVOKED", "REVOKED", []string{"ACTIVE", "SUSPENDED"}},
	}[body.Status.Code]
	reason := strings.TrimSpace(body.Status.Message)
	if !ok || len(reason) > 500 {
		invalid(w, "status.code is ACTIVATE, SUSPEND or REVOKE, and status.message says why in at most 500 bytes")
		return
	}
	individual, ok := e.whose(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "certificateId")
	err := pgx.BeginFunc(r.Context(), e.DB(), func(tx pgx.Tx) error {
		var before string
		if err := tx.QueryRow(r.Context(), `SELECT c.status FROM certificates c JOIN people p ON p.id = c.person_id WHERE c.id = $1 AND p.national_print = $2 FOR UPDATE OF c`,
			id, e.print(individual)).Scan(&before); err != nil {
			return err
		}
		tag, err := tx.Exec(r.Context(), `UPDATE certificates SET status = $2, reason = $3 WHERE id = $1 AND status = ANY ($4)`, id, change.to, reason, change.from)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errTransition(before)
		}
		if err := blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: "certificate." + strings.ToLower(change.to), Target: "certificate:" + id}); err != nil {
			return err
		}
		return e.write(r.Context(), tx, individual, record{Action: "certificate.status", Client: c.Name, CertificateID: id, Status: change.to, Message: reason})
	})
	var from errTransition
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		missing(w, "certificate of this person")
	case errors.As(err, &from):
		blocksdk.Fail(w, http.StatusUnprocessableEntity, "NOT_ALLOWED", "a certificate that is "+string(from)+" cannot become "+change.to)
	case err != nil:
		blocksdk.Broken(w, r, err)
	default:
		blocksdk.Answer(w, http.StatusOK, certificateAnswer{ResponseTimestamp: now(),
			Status: govStatus{change.said, "In this block. To end the certificate everywhere, the person does it in the application that has it"}})
	}
}

type errTransition string

func (e errTransition) Error() string { return string(e) }
