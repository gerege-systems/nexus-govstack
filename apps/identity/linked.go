package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// These are GovStack's endpoints for a wallet application on the person's
// phone. The page shows a code (link-code), the wallet scans it
// (link-transaction), signs the person in and asks for consent there
// (authenticate, consent), and the page gets the authorization code
// (link-auth-code).

const (
	headerXSRF = "X-XSRF-TOKEN"
	cookieXSRF = "XSRF-TOKEN"

	// GovStack's tests have a code run out in thirty seconds. A page shows a new
	// one before that.
	linkCodeLife = 30 * time.Second
	// How long an answer is waited for before the page is told to ask again.
	longPoll     = 2 * time.Second
	codesAtATime = 200
	triesInAll   = 3
)

// xsrf keeps out other sites' pages: they cannot send the header, and where
// there is the cookie the two have to be the same.
func (i *identity) xsrf(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		given := r.Header.Get(headerXSRF)
		c, err := r.Cookie(cookieXSRF)
		if given == "" || err == nil && c.Value != given {
			blocksdk.Fail(w, http.StatusForbidden, "XSRF", "the "+headerXSRF+" header is missing, or is not the "+cookieXSRF+" cookie's")
			return
		}
		next(w, r)
	}
}

func (i *identity) newLinkCode(ctx context.Context, transaction []byte) (string, time.Time, error) {
	var live int
	if err := i.DB().QueryRow(ctx, `SELECT count(*) FROM attempts WHERE transaction_hash = $1 AND expires_at > now()`, transaction).Scan(&live); err != nil {
		return "", time.Time{}, err
	}
	if live >= codesAtATime {
		return "", time.Time{}, mistake("invalid_transaction")
	}
	code, ends := secret(), time.Now().Add(linkCodeLife)
	_, err := i.DB().Exec(ctx, `INSERT INTO attempts (transaction_hash, status, code_hash, code_expires_at, expires_at) VALUES ($1, 'unlinked', $2, $3, $4)`,
		transaction, hashed(code), ends, time.Now().Add(attemptLife))
	return code, ends, err
}

func iso(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func (i *identity) linkCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
	}
	err := read(r, &body)
	var t *transaction
	if err == nil {
		t, err = i.transactionBy(r.Context(), hashed(body.TransactionID))
	}
	if err == nil && t == nil {
		err = mistake("invalid_transaction_id")
	}
	var code string
	var ends time.Time
	if err == nil {
		code, ends, err = i.newLinkCode(r.Context(), t.hash)
	}
	respond(w, r, map[string]string{"transactionId": body.TransactionID, "linkCode": code, "expireDateTime": iso(ends)}, err)
}

type linked struct {
	id        string
	at        *time.Time
	consented bool
	person    string
	signedAt  *time.Time
}

// codeOf finds what a page asks about: a code and the transaction it is for.
func (i *identity) codeOf(ctx context.Context, transactionID, code string) (*transaction, *linked, error) {
	var l linked
	var hash []byte
	err := i.DB().QueryRow(ctx, `SELECT id::text, transaction_hash, linked_at, accepted_claims IS NOT NULL, coalesce(person_id::text, ''), authenticated_at
		FROM attempts WHERE code_hash = $1 AND expires_at > now()`, hashed(code)).Scan(&l.id, &hash, &l.at, &l.consented, &l.person, &l.signedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, mistake("invalid_link_code")
	}
	if err != nil {
		return nil, nil, err
	}
	t, err := i.transactionBy(ctx, hashed(transactionID))
	if err != nil {
		return nil, nil, err
	}
	if t == nil {
		return nil, nil, mistake("invalid_transaction_id")
	}
	if string(t.hash) != string(hash) {
		return nil, nil, mistake("invalid_link_code")
	}
	return t, &l, nil
}

// await looks again and again until done, for as long as a long poll takes.
func (i *identity) await(ctx context.Context, transactionID, code string, done func(*linked) bool) (*transaction, *linked, error) {
	for end := time.Now().Add(longPoll); ; {
		t, l, err := i.codeOf(ctx, transactionID, code)
		if err != nil || done(l) || time.Now().After(end) {
			return t, l, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// linkStatus says when a wallet has scanned the code. Without linkStatus in the
// answer none has yet, and the page asks again: GovStack's tests want no error.
func (i *identity) linkStatus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
		LinkCode      string `json:"linkCode"`
	}
	err := read(r, &body)
	answer := map[string]string{"transactionId": body.TransactionID}
	if err == nil {
		// A transaction that is over is said before what is wrong with the code.
		var t *transaction
		if t, err = i.transactionBy(r.Context(), hashed(body.TransactionID)); err == nil && t == nil {
			err = mistake("invalid_transaction_id")
		}
	}
	if err == nil {
		var l *linked
		_, l, err = i.await(r.Context(), body.TransactionID, body.LinkCode, func(l *linked) bool { return l.at != nil })
		if err == nil && l.at != nil {
			answer["linkStatus"], answer["linkedDateTime"] = "LINKED", iso(*l.at)
		}
	}
	respond(w, r, answer, err)
}

type authCode struct {
	Code        string `json:"code"`
	RedirectURI string `json:"redirectUri"`
	State       string `json:"state"`
	Nonce       string `json:"nonce"`
}

func (i *identity) linkAuthCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
		LinkedCode    string `json:"linkedCode"`
	}
	err := read(r, &body)
	var t *transaction
	var l *linked
	if err == nil {
		t, l, err = i.await(r.Context(), body.TransactionID, body.LinkedCode, func(l *linked) bool { return l.consented })
	}
	if err == nil && !l.consented {
		err = mistake("response_timeout")
	}
	var code string
	if err == nil {
		_, code, err = i.complete(r.Context(), t, &attempt{id: l.id, person: l.person, at: *l.signedAt})
		if errors.Is(err, errOver) {
			err = mistake("invalid_transaction_id")
		}
	}
	if err != nil {
		respond(w, r, authCode{}, err)
		return
	}
	respond(w, r, authCode{code, t.redirect, t.state, t.nonce}, nil)
}

// linkTransaction is the wallet's first request. The code works once.
func (i *identity) linkTransaction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LinkCode string `json:"linkCode"`
	}
	err := read(r, &body)
	var t *transaction
	id := secret()
	if err == nil {
		var hash []byte
		err = i.DB().QueryRow(r.Context(), `UPDATE attempts SET status = 'linked', linked_hash = $2, linked_at = now()
			WHERE code_hash = $1 AND status = 'unlinked' AND code_expires_at > now() RETURNING transaction_hash`, hashed(body.LinkCode), hashed(id)).Scan(&hash)
		if errors.Is(err, pgx.ErrNoRows) {
			err = mistake("invalid_link_code")
		}
		if err == nil {
			t, err = i.transactionBy(r.Context(), hash)
		}
		if err == nil && t == nil {
			err = mistake("invalid_transaction")
		}
	}
	if err != nil {
		respond(w, r, nil, err)
		return
	}
	respond(w, r, map[string]any{"linkTransactionId": id, "clientName": t.client.name, "logoUrl": t.client.logo, "authorizeScopes": t.scopes,
		"essentialClaims": t.essential, "voluntaryClaims": t.voluntary, "authFactors": i.provider.factors(), "configs": map[string]any{}}, nil)
}

func (i *identity) linkedAuthenticate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LinkedTransactionID string      `json:"linkedTransactionId"`
		IndividualID        string      `json:"individualId"`
		ChallengeList       []challenge `json:"challengeList"`
	}
	err := read(r, &body)
	if err == nil {
		err = i.signInLinked(r.Context(), hashed(body.LinkedTransactionID), body.IndividualID, body.ChallengeList)
	}
	respond(w, r, map[string]string{"linkedTransactionId": body.LinkedTransactionID}, err)
}

func (i *identity) signInLinked(ctx context.Context, linkedID []byte, individual string, challenges []challenge) error {
	if strings.TrimSpace(individual) == "" {
		return mistake("invalid_identifier")
	}
	if len(challenges) != 1 {
		return mistake("invalid_no_of_challenges")
	}
	a, err := i.attemptBy(ctx, `linked_hash = $1 AND status = 'linked' AND expires_at > now()`, linkedID)
	if err != nil {
		return err
	}
	if a == nil {
		return mistake("invalid_transaction_id")
	}
	t, err := i.transactionBy(ctx, a.transaction)
	if err != nil {
		return err
	}
	if t == nil {
		return mistake("invalid_transaction")
	}
	national, ok, err := i.resolve(ctx, individual)
	if err != nil {
		return err
	}
	target := i.print("national", individual)
	if ok {
		target = i.print("national", national)
	}
	// Counted before it is tried, so that many at once are no way around it: for
	// the wallet, and as a failed try for the person it is made for, since a PIN
	// is not to be guessed by starting over, nor a phone to ring for ever.
	var try string
	if err := pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		if err := i.mayAsk(ctx, tx, target); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE attempts SET failures = failures + 1 WHERE id = $1 AND status = 'linked' AND failures < $2`, a.id, triesInAll)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return mistake("invalid_transaction_id")
		}
		return tx.QueryRow(ctx, `INSERT INTO attempts (transaction_hash, status, failures, target_print, expires_at) VALUES ($1, 'refused', 1, $2, now() + interval '10 minutes')
			RETURNING id::text`, a.transaction, target).Scan(&try)
	}); errors.Is(err, errAskedTooOften) {
		return mistake("auth_failed")
	} else if err != nil {
		return err
	}
	if !ok {
		return mistake("auth_failed")
	}
	who, err := i.provider.answer(ctx, national, t.client.name, challenges[0])
	if errors.Is(err, errNotProven) || err == nil && who.id != national {
		return mistake("auth_failed")
	}
	if err != nil {
		// The provider's trouble is not the person's. But a wallet that goes away
		// has rung the phone.
		if ctx.Err() == nil {
			err = errors.Join(err, i.forget(ctx, try))
		}
		return err
	}
	ctx = context.WithoutCancel(ctx)
	if err := i.forget(ctx, try); err != nil {
		return err
	}
	if err := i.approve(ctx, a, who); err != nil {
		return err
	}
	if a, err = i.attemptBy(ctx, `id = $1`, a.id); err != nil {
		return err
	}
	if a == nil || a.status != "approved" {
		return mistake("auth_failed")
	}
	return nil
}

// names are a list, or the same in one text with spaces between.
type names []string

func (n *names) UnmarshalJSON(raw []byte) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		*n = strings.Fields(one)
		return nil
	}
	return json.Unmarshal(raw, (*[]string)(n))
}

// linkedConsent takes what the person chose in the wallet.
func (i *identity) linkedConsent(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LinkedTransactionID      string `json:"linkedTransactionId"`
		PermittedAuthorizeScopes names  `json:"permittedAuthorizeScopes"`
		AcceptedClaims           names  `json:"acceptedClaims"`
	}
	err := read(r, &body)
	var a *attempt
	var t *transaction
	if err == nil {
		a, err = i.attemptBy(r.Context(), `linked_hash = $1 AND expires_at > now()`, hashed(body.LinkedTransactionID))
	}
	if err == nil && a != nil {
		t, err = i.transactionBy(r.Context(), a.transaction)
	}
	switch {
	case err != nil:
	case t == nil:
		err = mistake("invalid_transaction_id")
	case a.status != "approved":
		err = mistake("invalid_transaction")
	case !subset(body.PermittedAuthorizeScopes, t.scopes):
		err = mistake("invalid_permitted_scope")
	case !subset(body.AcceptedClaims, t.claims()):
		err = mistake("invalid_accepted_claim")
	default:
		err = i.accept(r.Context(), a, body.AcceptedClaims, body.PermittedAuthorizeScopes)
	}
	respond(w, r, map[string]string{"linkedTransactionId": body.LinkedTransactionID}, err)
}
