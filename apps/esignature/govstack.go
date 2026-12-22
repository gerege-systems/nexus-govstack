package main

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const headerPseudonym = "X-Pseodonym-Token"

var formats = []string{"XAdES", "CAdES", "ASIC", "JWS", "PAdES"}

// hashOrder is GovStack's request for a signature on a hash.
type hashOrder struct {
	Format           string `json:"format"`
	Hash             string `json:"hash"`
	HashType         string `json:"hashType"`
	DataToBeShown    string `json:"dataToBeDisplayed"`
	Nonce            string `json:"nonce"`
	State            string `json:"state"`
	RequestTimestamp string `json:"requestTimestamp"`
	CallbackURL      string `json:"callbackUrl"`
}

// request is what the order asks of a person, or an error that says what is
// wrong with it, whose text is for the caller.
func (o hashOrder) request(client string) (*request, error) {
	hash, known := hashTypes[o.HashType]
	raw, err := base64.StdEncoding.DecodeString(o.Hash)
	text := client + ": " + strings.TrimSpace(o.DataToBeShown)
	switch {
	case !slices.Contains(formats, o.Format):
		return nil, errors.New("format is one of " + strings.Join(formats, ", "))
	case !known:
		return nil, errors.New("hashType is SHA2-256, SHA2-384 or SHA2-512: the national authority signs no others")
	case err != nil || len(raw) != hash.Size():
		return nil, errors.New("hash is " + o.HashType + " in base64")
	case strings.TrimSpace(o.DataToBeShown) == "" || utf8.RuneCountInString(text) > maxText:
		return nil, errors.New("dataToBeDisplayed is what the person reads on their phone after your system's name; the two together have at most 60 characters")
	case len(o.Nonce) > 200 || len(o.State) > 1000:
		return nil, errors.New("nonce has at most 200 characters, and state 1000")
	}
	return &request{kind: kindHash, signatureType: withDevice, nonce: o.Nonce, order: order{Text: text, Title: strings.TrimSpace(o.DataToBeShown),
		Format: o.Format, Hash: raw, HashType: o.HashType, State: o.State}}, nil
}

// refuse answers a request that could not be started.
func (e *esignature) refuse(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errAskedTooOften):
		blocksdk.Fail(w, http.StatusTooManyRequests, "ASKED_TOO_OFTEN", err.Error())
	case errors.Is(err, errNonceUsed):
		blocksdk.Fail(w, http.StatusBadRequest, "NONCE_USED", err.Error())
	case errors.Is(err, errNoCertificate):
		blocksdk.Fail(w, http.StatusUnprocessableEntity, "NO_CERTIFICATE", err.Error())
	default:
		blocksdk.Broken(w, r, err)
	}
}

const tokenLife = 10 * time.Minute

// pseudonymToken says that a pseudonym is somebody's, for signPseudonym.
func (e *esignature) pseudonymToken(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	pseudonym := tidy(chi.URLParam(r, "pseudonym"))
	s, err := e.signerBy(r.Context(), "pseudonym", pseudonym)
	if err == nil && s == nil {
		missing(w, "pseudonym")
		return
	}
	var token string
	if err == nil {
		var signer jose.Signer
		if signer, err = jose.NewSigner(jose.SigningKey{Algorithm: jose.EdDSA, Key: e.SigningKey()}, (&jose.SignerOptions{}).WithType("JWT")); err == nil {
			token, err = jwt.Signed(signer).Claims(jwt.Claims{Subject: pseudonym, Audience: jwt.Audience{c.ID}, IssuedAt: jwt.NewNumericDate(time.Now()),
				Expiry: jwt.NewNumericDate(time.Now().Add(tokenLife))}).Serialize()
		}
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]string{"jwt": token})
}

func (e *esignature) pseudonymIn(token string, c blocksdk.Client) (string, bool) {
	parsed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.EdDSA})
	if err != nil {
		return "", false
	}
	var claims jwt.Claims
	if err := parsed.Claims(e.SigningKey().Public(), &claims); err != nil || claims.Expiry == nil {
		return "", false
	}
	return claims.Subject, claims.ValidateWithLeeway(jwt.Expected{AnyAudience: jwt.Audience{c.ID}}, 0) == nil
}

// signPseudonym has a person sign a hash. Without a token the browser is sent to
// the page on which the person writes their pseudonym.
func (e *esignature) signPseudonym(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body hashOrder
	if !blocksdk.Read(w, r, &body) {
		return
	}
	q, err := body.request(c.Name)
	if err != nil {
		invalid(w, err.Error())
		return
	}
	token := r.Header.Get(headerPseudonym)
	if token == "" {
		var to string
		err := e.DB().QueryRow(r.Context(), `SELECT url FROM callbacks WHERE client_id = $1 AND ($2 = '' OR url = $2) ORDER BY created_at LIMIT 1`, c.ID, body.CallbackURL).Scan(&to)
		if errors.Is(err, pgx.ErrNoRows) {
			blocksdk.Fail(w, http.StatusUnprocessableEntity, "NO_CALLBACK", "register the address that the person comes back to first, at /v1/callbacks; or send "+headerPseudonym)
			return
		}
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		w.Header().Set("Location", "/v1/sign/interactivePseudonym?"+url.Values{"format": {body.Format}, "hash": {body.Hash}, "hashType": {body.HashType},
			"dataToBeDisplayed": {body.DataToBeShown}, "requestTimestamp": {body.RequestTimestamp}, "nonce": {body.Nonce}, "state": {body.State}, "callbackUrl": {to}}.Encode())
		w.WriteHeader(http.StatusFound)
		return
	}
	pseudonym, ok := e.pseudonymIn(token, c)
	if !ok {
		invalid(w, headerPseudonym+" is not a token that this block gave you in the last ten minutes")
		return
	}
	s, err := e.signerBy(r.Context(), "pseudonym", pseudonym)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if s == nil {
		missing(w, "pseudonym")
		return
	}
	if !q.fits(s.holder) {
		blocksdk.Fail(w, http.StatusUnprocessableEntity, "HASH_TOO_LONG", "this person's key signs only SHA2-256")
		return
	}
	q.order.Individual = s.individual
	if err := e.start(r.Context(), c, q, s.holder, nil); err != nil {
		e.refuse(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]string{"signatureId": q.id, "nonce": q.nonce, "state": q.order.State, "verificationCode": q.code})
}

// fits reports whether the person's key signs a hash of this type: those on
// elliptic curves take SHA-256 only, which is also what documents have.
func (q *request) fits(h *holder) bool {
	c, err := x509.ParseCertificate(h.Certificate)
	return err == nil && (c.PublicKeyAlgorithm == x509.RSA || q.kind == kindDocument || q.order.HashType == "SHA2-256")
}

type signatureAnswer struct {
	Signature          string     `json:"signature,omitempty"`
	Certificate        string     `json:"certificate,omitempty"`
	ResponseTimestamp  *time.Time `json:"responseTimestamp"`
	SignatureTimestamp string     `json:"signatureTimestamp,omitempty"`
	Status             govStatus  `json:"status"`
}

func (e *esignature) answerOf(ctx context.Context, q *request) (signatureAnswer, error) {
	a := signatureAnswer{ResponseTimestamp: now(), Status: said(q.status, q.message)}
	if q.status != "signed" {
		return a, nil
	}
	got, err := e.resultOf(ctx, q.id)
	if err != nil {
		return a, err
	}
	c, err := x509.ParseCertificate(got.Certificate)
	if err != nil {
		return a, err
	}
	a.Signature, a.Certificate, a.SignatureTimestamp = b64(inFormat(q.order.Format, got.Signature, c.PublicKey)), pemOf(got.Certificate), b64(got.Stamp)
	return a, nil
}

func (e *esignature) signResponse(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	q, err := e.requestBy(r.Context(), `id = $1 AND client_id = $2 AND kind = 'hash'`, chi.URLParam(r, "signatureId"), c.ID)
	var a signatureAnswer
	if err == nil && q != nil {
		if q.status == "waiting" {
			// GovStack's API has no word for this: it asks when it was called back.
			blocksdk.Fail(w, http.StatusNotFound, "NOT_READY", "the person has not signed yet; ask again")
			return
		}
		a, err = e.answerOf(r.Context(), q)
	}
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
	case q == nil:
		missing(w, "signature of yours")
	default:
		blocksdk.Answer(w, http.StatusOK, a)
	}
}

// signOnetime has somebody sign who has registered nothing here: who they are is
// in the Identity block's token. It answers when they have.
func (e *esignature) signOnetime(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body hashOrder
	if !blocksdk.Read(w, r, &body) {
		return
	}
	q, err := body.request(c.Name)
	if err != nil {
		invalid(w, err.Error())
		return
	}
	individual, ok := e.whose(w, r)
	if !ok {
		return
	}
	q.signatureType, q.order.Individual = oneTime, individual
	if err := e.start(r.Context(), c, q, nil, nil); err != nil {
		e.refuse(w, r, err)
		return
	}
	id := q.id
	w.Header().Set("X-Signature-Id", id)
	if q, err = e.waitFor(r.Context(), id); err == nil && q == nil {
		err = errors.New("the request is gone")
	}
	var a signatureAnswer
	if err == nil {
		if q.status == "waiting" {
			q.message = "the person has not signed yet; ask /v1/sign/response/" + id
		}
		a, err = e.answerOf(r.Context(), q)
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, a)
}

func (e *esignature) listCallbacks(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	rows, err := e.DB().Query(r.Context(), `SELECT url FROM callbacks WHERE client_id = $1 ORDER BY created_at`, c.ID)
	var all []string
	if err == nil {
		all, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"callbacks": append([]string{}, all...)})
}

// addCallback registers where the page sends people back to. Nobody is sent to
// another address, and an address is one client's: it is how the page knows
// whose request it has.
func (e *esignature) addCallback(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		URL string `json:"url"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	u, err := url.Parse(body.URL)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(body.URL) > 1000 || u.Scheme != "https" && (u.Scheme != "http" || !e.plainHTTP) {
		invalid(w, "url is an https address of your service, without a fragment")
		return
	}
	e.changeCallback(w, r, c, "callback.add", `INSERT INTO callbacks (url, client_id) VALUES ($1, $2)`, body.URL)
}

func (e *esignature) removeCallback(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		URL string `json:"url"`
	}
	if blocksdk.Read(w, r, &body) {
		e.changeCallback(w, r, c, "callback.remove", `DELETE FROM callbacks WHERE url = $1 AND client_id = $2`, body.URL)
	}
}

func (e *esignature) changeCallback(w http.ResponseWriter, r *http.Request, c blocksdk.Client, action, query, address string) {
	err := pgx.BeginFunc(r.Context(), e.DB(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), query, address, c.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: action, Target: "callback:" + address})
	})
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg) && pg.Code == "23505":
		blocksdk.Fail(w, http.StatusConflict, "TAKEN", "this address is registered already")
	case errors.Is(err, pgx.ErrNoRows):
		missing(w, "callback of yours")
	case err != nil:
		blocksdk.Broken(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
