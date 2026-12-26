package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" // #nosec G505 -- RFC 6238's, which is what authenticator applications do
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
	"rsc.io/qr"
)

const (
	// proofLife is how long a passkey or an authenticator does without the e-ID:
	// an e-ID that was revoked is noticed no later.
	proofLife = 90 * 24 * time.Hour
	// freshness is how recent the sign-in with the e-ID is that adds a way.
	freshness = 10 * time.Minute
	// codeFailures in a row put an authenticator off until its person signs in
	// with their e-ID: six digits can be guessed by one who may go on for ever.
	codeFailures = 20
	maxPasskeys  = 10
	maxSignature = 64 << 10

	didAddWay    = "way.added"
	didRemoveWay = "way.removed"

	wayPasskey       = "Passkey"
	wayAuthenticator = "Authenticator"
)

var (
	amrPasskey       = []string{"pop", "user", "mfa"}
	amrAuthenticator = []string{"otp"}
)

// ---------------------------------------------------------- what is kept

// fresh reports whether the person has just shown their e-ID.
func (s *session) fresh() bool { return s.level == levelHigh && time.Since(s.at) < freshness }

// proven reads what the provider said of a person last. nil when that was too
// long ago, or the person was disabled.
func (i *identity) proven(ctx context.Context, person string) (attributes map[string]string, err error) {
	var sealed []byte
	err = i.DB().QueryRow(ctx, `SELECT kept FROM people WHERE id = $1 AND disabled_at IS NULL AND kept IS NOT NULL AND proved_at > $2`,
		person, time.Now().Add(-proofLife)).Scan(&sealed)
	if err != nil {
		return nil, ignoreNone(err)
	}
	return attributes, i.openJSON(sealed, "kept:"+person, &attributes)
}

const hasWay = `(EXISTS (SELECT FROM passkeys WHERE person_id = people.id) OR EXISTS (SELECT FROM authenticators WHERE person_id = people.id AND confirmed_at IS NOT NULL))`

// prove keeps what the provider has just said, for a person who has another way
// to sign in, and forgets it for one who has none.
func (i *identity) prove(ctx context.Context, tx pgx.Tx, person string, attributes map[string]string, at time.Time) error {
	sealed, err := i.sealJSON(attributes, "kept:"+person)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE people SET kept = CASE WHEN `+hasWay+` THEN $2::bytea END, proved_at = CASE WHEN `+hasWay+` THEN $3::timestamptz END WHERE id = $1`, person, sealed, at); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE authenticators SET failures = 0 WHERE person_id = $1`, person)
	return err
}

// addedWay and removedWay write down what the person did, and to the person.
func (i *identity) addedWay(ctx context.Context, tx pgx.Tx, s *session, way, name string) error {
	if err := i.prove(ctx, tx, s.person, s.attributes, s.at); err != nil {
		return err
	}
	return i.changedWay(ctx, tx, s, didAddWay, "нэмлээ", way, name)
}

func (i *identity) removedWay(ctx context.Context, tx pgx.Tx, s *session, way, name string) error {
	if _, err := tx.Exec(ctx, `UPDATE people SET kept = NULL, proved_at = NULL WHERE id = $1 AND NOT `+hasWay, s.person); err != nil {
		return err
	}
	return i.changedWay(ctx, tx, s, didRemoveWay, "хаслаа", way, name)
}

func (i *identity) changedWay(ctx context.Context, tx pgx.Tx, s *session, action, did, way, name string) error {
	about := strings.Trim(way+" · "+name, " ·")
	if err := i.note(ctx, tx, s.person, "person", action, map[string]any{"browser": about}); err != nil {
		return err
	}
	return i.write(ctx, tx, s.attributes, "Нэвтрэх арга "+did, fmt.Sprintf("Таны нэвтрэх аргуудаас нэгийг %s.\n\nАрга: %s\nХэзээ: %s (Улаанбаатарын цаг)\n\n"+
		"Та өөрөө бол юу ч хийх шаардлагагүй. Та биш бол эндээс шалгана уу: %s", did, about, when(time.Now()), i.myPage()))
}

// ---------------------------------------------------------- passkeys

// passkeyOwner is a person as the WebAuthn library sees them. The handle is
// this block's own id of them, which their devices keep.
type passkeyOwner struct {
	id, name string
	keys     []webauthn.Credential
}

func (o *passkeyOwner) WebAuthnID() []byte                         { return []byte(o.id) }
func (o *passkeyOwner) WebAuthnName() string                       { return o.name }
func (o *passkeyOwner) WebAuthnDisplayName() string                { return o.name }
func (o *passkeyOwner) WebAuthnCredentials() []webauthn.Credential { return o.keys }

func (i *identity) passkeyOwner(ctx context.Context, person, name string) (*passkeyOwner, error) {
	rows, err := i.DB().Query(ctx, `SELECT credential FROM passkeys WHERE person_id::text = $1`, person)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[webauthn.Credential])
	return &passkeyOwner{person, name, keys}, err
}

func (i *identity) relyingParty() (*webauthn.WebAuthn, error) {
	u, err := url.Parse(i.issuer)
	if err != nil {
		return nil, err
	}
	return webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: u.Host, RPOrigins: []string{i.issuer}})
}

// spend gives what a device was asked to sign, once.
func (i *identity) spend(ctx context.Context, table string, hash []byte) (*webauthn.SessionData, error) {
	var asked *webauthn.SessionData
	err := pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT passkey FROM `+table+` WHERE hash = $1 FOR UPDATE`, hash).Scan(&asked); err != nil {
			return ignoreNone(err)
		}
		_, err := tx.Exec(ctx, `UPDATE `+table+` SET passkey = NULL WHERE hash = $1`, hash)
		return err
	})
	return asked, err
}

type passkeyBody struct {
	TransactionID string          `json:"transactionId"`
	Credential    json.RawMessage `json:"credential"`
}

// passkeyOnPage signs somebody in with a passkey: first without a credential,
// for what the device is to sign, and then with it. Nobody says who they are;
// the device does.
func (i *identity) passkeyOnPage(w http.ResponseWriter, r *http.Request) {
	var body passkeyBody
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := i.onPage(w, r, body.TransactionID)
	if t == nil || !offered(w, t, levelSubstantial) {
		return
	}
	rp, err := i.relyingParty()
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	ctx := r.Context()
	if len(body.Credential) == 0 {
		options, asked, err := rp.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		if err == nil {
			_, err = i.DB().Exec(ctx, `UPDATE transactions SET passkey = $2 WHERE hash = $1`, t.hash, asked)
		}
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		blocksdk.Answer(w, http.StatusOK, options)
		return
	}
	asked, err := i.spend(ctx, "transactions", t.hash)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	person, err := i.passkeySays(ctx, rp, asked, body.Credential)
	if err != nil {
		slog.InfoContext(ctx, "a passkey was refused", "log_type", "security", "error", err)
		notProven(w)
		return
	}
	i.enter(w, r, t, person, levelSubstantial, amrPasskey)
}

// passkeySays checks a device's answer and gives whose it is.
func (i *identity) passkeySays(ctx context.Context, rp *webauthn.WebAuthn, asked *webauthn.SessionData, raw []byte) (string, error) {
	if asked == nil {
		return "", errors.New("nothing was asked, or it was answered")
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return "", err
	}
	var owner *passkeyOwner
	key, err := rp.ValidateDiscoverableLogin(func(_, handle []byte) (_ webauthn.User, err error) {
		owner, err = i.passkeyOwner(ctx, string(handle), "")
		return owner, err
	}, *asked, parsed)
	if err != nil {
		return "", err
	}
	// A counter that went backwards is a copy of the device.
	if key.Authenticator.CloneWarning {
		return "", errors.New("the passkey may have been copied")
	}
	tag, err := i.DB().Exec(ctx, `UPDATE passkeys SET credential = $3, used_at = now() WHERE person_id = $1 AND credential_id = $2`, owner.id, key.ID, key)
	if err == nil && tag.RowsAffected() == 0 {
		err = errors.New("the passkey was removed")
	}
	return owner.id, err
}

// mePasskey adds a passkey, in the same two steps.
func (i *identity) mePasskey(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSignature)
	var body passkeyBody
	if !ownPage(w, r) || !blocksdk.Read(w, r, &body) {
		return
	}
	ctx := r.Context()
	s, err := i.sessionOf(r)
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err == nil && (s == nil || !s.fresh() || kind != "application/json") {
		blocksdk.Fail(w, http.StatusForbidden, "SIGN_IN_AGAIN", "a passkey is added right after a sign-in with the e-ID")
		return
	}
	var rp *webauthn.WebAuthn
	var owner *passkeyOwner
	if err == nil {
		rp, err = i.relyingParty()
	}
	if err == nil {
		owner, err = i.passkeyOwner(ctx, s.person, s.attributes["name"])
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if len(owner.keys) >= maxPasskeys {
		blocksdk.Fail(w, http.StatusConflict, "TOO_MANY", "remove a passkey first")
		return
	}
	if len(body.Credential) == 0 {
		var have []protocol.CredentialDescriptor
		for _, k := range owner.keys {
			have = append(have, k.Descriptor())
		}
		options, asked, err := rp.BeginRegistration(owner, webauthn.WithExclusions(have), webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(), UserVerification: protocol.VerificationRequired}))
		if err == nil {
			_, err = i.DB().Exec(ctx, `UPDATE sessions SET passkey = $2 WHERE hash = $1`, s.hash, asked)
		}
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		blocksdk.Answer(w, http.StatusOK, options)
		return
	}
	asked, err := i.spend(ctx, "sessions", s.hash)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	var key *webauthn.Credential
	wrong := errors.New("nothing was asked, or it was answered")
	if asked != nil {
		var parsed *protocol.ParsedCredentialCreationData
		if parsed, wrong = protocol.ParseCredentialCreationResponseBytes(body.Credential); wrong == nil {
			key, wrong = rp.CreateCredential(owner, *asked, parsed)
		}
	}
	if wrong != nil {
		slog.InfoContext(ctx, "a new passkey was refused", "log_type", "security", "error", wrong)
		notProven(w)
		return
	}
	if err := pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) error {
		name := browserOf(r.UserAgent())
		tag, err := tx.Exec(ctx, `INSERT INTO passkeys (person_id, credential_id, credential, name) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, s.person, key.ID, key, name)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return i.addedWay(ctx, tx, s, wayPasskey, name)
	}); err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (i *identity) meRemovePasskey(_ http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error {
	var name string
	if err := tx.QueryRow(r.Context(), `DELETE FROM passkeys WHERE person_id = $1 AND id::text = $2 RETURNING name`, s.person, r.PostFormValue("passkey")).Scan(&name); err != nil {
		return ignoreNone(err)
	}
	return i.removedWay(r.Context(), tx, s, wayPasskey, name)
}

// ---------------------------------------------------------- authenticator

const codeStep = 30 // seconds

var secretText = base32.StdEncoding.WithPadding(base32.NoPadding)

// codeAt is RFC 6238's code, of six digits, for one step of time.
func codeAt(key []byte, step int64) string {
	h := hmac.New(sha1.New, key)
	_ = binary.Write(h, binary.BigEndian, step) // a hash takes everything
	sum := h.Sum(nil)
	return fmt.Sprintf("%06d", binary.BigEndian.Uint32(sum[sum[len(sum)-1]&15:])&0x7fffffff%1000000)
}

// codeFits gives the step that a code is of, among the present one and those
// next to it (a phone's clock may be off) that are later than used. 0 is none.
func codeFits(key []byte, code string, used int64, now time.Time) (step int64) {
	for n := now.Unix()/codeStep - 1; n <= now.Unix()/codeStep+1; n++ {
		if subtle.ConstantTimeCompare([]byte(codeAt(key, n)), []byte(code)) == 1 && n > used && step == 0 {
			step = n
		}
	}
	return step
}

func tidyCode(code string) string { return strings.Join(strings.Fields(code), "") }

// codeOnPage signs somebody in with their number and their application's code.
// It answers the same for a number that is nobody's as for a wrong code.
func (i *identity) codeOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TransactionID string `json:"transactionId"`
		IndividualID  string `json:"individualId"`
		Code          string `json:"code"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := i.onPage(w, r, body.TransactionID)
	if t == nil || !offered(w, t, levelLow) {
		return
	}
	ctx := r.Context()
	to, err := i.addressee(ctx, body.IndividualID)
	if err == nil && !to.known { // a register's number has capitals
		to, err = i.addressee(ctx, strings.ToUpper(body.IndividualID))
	}
	var person string
	if err == nil {
		err = pgx.BeginFunc(ctx, i.DB(), func(tx pgx.Tx) (err error) {
			person, err = i.codeSays(ctx, tx, t, &to, tidyCode(body.Code))
			return err
		})
	}
	switch {
	case err != nil:
		i.notStarted(w, r, err)
	case person == "":
		notProven(w)
	default:
		i.enter(w, r, t, person, levelLow, amrAuthenticator)
	}
}

// codeSays gives whose code it is, or "". Wrong ones count as asks of that
// number do (mayAsk).
func (i *identity) codeSays(ctx context.Context, tx pgx.Tx, t *transaction, to *addressee, code string) (person string, err error) {
	if _, err := tx.Exec(ctx, `SELECT FROM transactions WHERE hash = $1 FOR NO KEY UPDATE`, t.hash); err != nil {
		return "", err
	}
	if err := i.mayTry(ctx, tx, t.hash); err != nil {
		return "", err
	}
	if err := i.mayAsk(ctx, tx, to); err != nil {
		return "", err
	}
	var id string
	var sealed []byte
	var used int64
	if to.known {
		err := tx.QueryRow(ctx, `SELECT p.id::text, a.sealed, a.step FROM people p JOIN authenticators a ON a.person_id = p.id
			WHERE (p.national_print = $1 OR p.register_print = $1) AND a.confirmed_at IS NOT NULL AND a.failures < $2 FOR UPDATE OF a`, to.target, codeFailures).Scan(&id, &sealed, &used)
		if ignoreNone(err) != nil {
			return "", err
		}
	}
	if id != "" {
		key, err := i.Open(sealed, "authenticator:"+id)
		if err != nil {
			return "", err
		}
		if step := codeFits(key, code, used, time.Now()); step != 0 {
			_, err := tx.Exec(ctx, `UPDATE authenticators SET step = $2, failures = 0, used_at = now() WHERE person_id = $1`, id, step)
			return id, err
		}
		if _, err := tx.Exec(ctx, `UPDATE authenticators SET failures = failures + 1 WHERE person_id = $1`, id); err != nil {
			return "", err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO attempts (transaction_hash, status, failures, asked_print, target_print, expires_at) VALUES ($1, 'refused', 1, $2, $3, now())`, t.hash, to.asked, to.target)
	return "", err
}

// meAuthenticator begins with an authenticator, and with a code from it ends.
func (i *identity) meAuthenticator(w http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error {
	ctx := r.Context()
	if !s.fresh() {
		w.Header().Set("Location", "/me/sign-in?again=1")
		return nil
	}
	if !r.PostForm.Has("code") {
		key := make([]byte, 20)
		_, _ = rand.Read(key) // never fails
		_, err := tx.Exec(ctx, `INSERT INTO authenticators (person_id, sealed) VALUES ($1, $2) ON CONFLICT (person_id) DO UPDATE
			SET sealed = EXCLUDED.sealed, step = 0, failures = 0, created_at = now() WHERE authenticators.confirmed_at IS NULL`, s.person, i.Seal(key, "authenticator:"+s.person))
		return err
	}
	var sealed []byte
	if err := tx.QueryRow(ctx, `SELECT sealed FROM authenticators WHERE person_id = $1 AND confirmed_at IS NULL FOR UPDATE`, s.person).Scan(&sealed); err != nil {
		return ignoreNone(err)
	}
	key, err := i.Open(sealed, "authenticator:"+s.person)
	if err != nil {
		return err
	}
	step := codeFits(key, tidyCode(r.PostFormValue("code")), 0, time.Now())
	if step == 0 {
		w.Header().Set("Location", "/me?"+url.Values{"wrong": {"code"}, "ui_locales": {languageOf(r)}}.Encode()+"#authenticator")
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE authenticators SET confirmed_at = now(), step = $2 WHERE person_id = $1`, s.person, step); err != nil {
		return err
	}
	return i.addedWay(ctx, tx, s, wayAuthenticator, "")
}

func (i *identity) meRemoveAuthenticator(_ http.ResponseWriter, r *http.Request, tx pgx.Tx, s *session) error {
	var was bool
	if err := tx.QueryRow(r.Context(), `DELETE FROM authenticators WHERE person_id = $1 RETURNING confirmed_at IS NOT NULL`, s.person).Scan(&was); err != nil || !was {
		return ignoreNone(err)
	}
	return i.removedWay(r.Context(), tx, s, wayAuthenticator, "")
}

// ---------------------------------------------------------- both

// offered reports whether a way of this level will do for the transaction. The
// page does not show the others.
func offered(w http.ResponseWriter, t *transaction, level string) bool {
	if !enough(level, t.level) {
		blocksdk.Fail(w, http.StatusForbidden, "NOT_ENOUGH", "this service needs a stronger way to sign in")
		return false
	}
	return true
}

func notProven(w http.ResponseWriter) {
	blocksdk.Fail(w, http.StatusForbidden, "NOT_PROVEN", "this did not show who it is")
}

// enter puts a person who has shown who they are into a transaction. The page
// then asks for its status, as after the e-ID.
func (i *identity) enter(w http.ResponseWriter, r *http.Request, t *transaction, person, level string, amr []string) {
	attributes, err := i.proven(r.Context(), person)
	if err == nil && attributes == nil {
		notProven(w)
		return
	}
	if err == nil {
		_, err = i.adopt(r.Context(), t, &session{person: person, attributes: attributes, at: time.Now(), level: level, amr: amr})
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// myWays are a person's ways to sign in, on their page.
type myWays struct {
	Fresh         bool // may add one now
	Passkeys      []myWay
	Authenticator *myWay
	Stopped       bool         // after too many wrong codes
	Picture       template.URL // of the authenticator that is being added
	Secret        string       // the same, to be typed
	Wrong         bool         // the code that was given
}

type myWay struct{ ID, Name, At, Used string }

func (i *identity) waysOf(r *http.Request, s *session) (*myWays, error) {
	ctx, m := r.Context(), &myWays{Fresh: s.fresh(), Wrong: r.URL.Query().Get("wrong") == "code"}
	used := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return when(*t)
	}
	rows, err := i.DB().Query(ctx, `SELECT id::text, name, created_at, used_at FROM passkeys WHERE person_id = $1 ORDER BY created_at`, s.person)
	if err != nil {
		return nil, err
	}
	if m.Passkeys, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (v myWay, err error) {
		var at time.Time
		var last *time.Time
		err = row.Scan(&v.ID, &v.Name, &at, &last)
		v.At, v.Used = when(at), used(last)
		return v, err
	}); err != nil {
		return nil, err
	}
	var sealed []byte
	var at, last *time.Time
	if err := i.DB().QueryRow(ctx, `SELECT sealed, confirmed_at, used_at, failures >= $2 FROM authenticators WHERE person_id = $1`, s.person, codeFailures).Scan(&sealed, &at, &last, &m.Stopped); err != nil {
		return m, ignoreNone(err)
	}
	if at != nil {
		m.Authenticator = &myWay{At: when(*at), Used: used(last)}
		return m, nil
	}
	if !m.Fresh {
		return m, nil // it was begun and left
	}
	key, err := i.Open(sealed, "authenticator:"+s.person)
	if err != nil {
		return nil, err
	}
	m.Secret = secretText.EncodeToString(key)
	here := strings.TrimPrefix(strings.TrimPrefix(i.issuer, "https://"), "http://")
	picture, err := pictureOf("otpauth://totp/" + url.PathEscape(here+":"+s.attributes["name"]) + "?secret=" + m.Secret + "&issuer=" + url.QueryEscape(here))
	m.Picture = template.URL(picture) // #nosec G203 -- our own picture
	return m, err
}

// pictureOf is a QR code as an address that has the whole of it.
func pictureOf(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	code.Scale = 6
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG()), nil
}
