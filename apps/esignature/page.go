package main

import (
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// The page is open to everybody: it has nothing of anybody's, and a signature is
// made on the person's phone. What it is asked to have signed comes in its
// address, so it shows whose request it is by the callback, which the client
// registered.

var pageTemplate = template.Must(template.ParseFS(page, "page/sign.html"))

type pageView struct {
	Wrong              bool
	Client, Text, Host string
	Order              hashOrder
	Lang, Switch       string // Switch is this page in the other language
	T                  map[string]string
}

// clientOf finds the client whose callback it is; nil when nobody's.
func (e *esignature) clientOf(ctx context.Context, callback string) (*blocksdk.Client, error) {
	var c blocksdk.Client
	err := e.DB().QueryRow(ctx, `SELECT k.id::text, k.name FROM callbacks b JOIN block_clients k ON k.id = b.client_id
		WHERE b.url = $1 AND k.revoked_at IS NULL AND $2 = ANY (k.permissions)`, callback, permSign).Scan(&c.ID, &c.Name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &c, err
}

func (e *esignature) interactive(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	v := pageView{Lang: "mn", Order: hashOrder{Format: q.Get("format"), Hash: q.Get("hash"), HashType: q.Get("hashType"), DataToBeShown: q.Get("dataToBeDisplayed"),
		Nonce: q.Get("nonce"), State: q.Get("state"), RequestTimestamp: q.Get("requestTimestamp"), CallbackURL: q.Get("callbackUrl")}}
	if l := q.Get("lang"); texts[l] != nil {
		v.Lang = l
	}
	v.T = texts[v.Lang]
	q.Set("lang", v.T["otherLang"])
	v.Switch = "?" + q.Encode()
	c, err := e.clientOf(r.Context(), v.Order.CallbackURL)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	status := http.StatusOK
	if v.Wrong = c == nil; !v.Wrong {
		_, err := v.Order.request(c.Name)
		v.Wrong = err != nil
		v.Client, v.Text = c.Name, strings.TrimSpace(v.Order.DataToBeShown)
		to, _ := url.Parse(v.Order.CallbackURL) // checked when it was registered
		v.Host = to.Host
	}
	if v.Wrong {
		status = http.StatusBadRequest
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.WriteHeader(status)
	_ = pageTemplate.Execute(w, v) // the browser went away
}

func (e *esignature) pageFile(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if name != "page.js" && name != "page.css" {
		missing(w, "file")
		return
	}
	http.ServeFileFS(w, r, page, "page/"+name)
}

type pageStatus struct {
	SignatureID string `json:"signatureId"`
	Status      string `json:"status"` // waiting, finishing, refused, expired, failed, done
	Code        string `json:"code,omitempty"`
	Goto        string `json:"goto,omitempty"`
}

// startOnPage asks the phone of whoever has the pseudonym. For one that nobody
// has it looks the same as for one who does not answer, so that the page does
// not say who is here.
func (e *esignature) startOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		hashOrder
		Pseudonym string `json:"pseudonym"`
	}
	if !jsonOnly(w, r) || !blocksdk.Read(w, r, &body) {
		return
	}
	c, err := e.clientOf(r.Context(), body.CallbackURL)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if c == nil {
		invalid(w, "callbackUrl is nobody's")
		return
	}
	q, err := body.request(c.Name)
	if err != nil {
		invalid(w, err.Error())
		return
	}
	// The page is open to everybody, so it has a limit of its own for each
	// system: nobody uses up what the system's key may do.
	if !e.Within(blocksdk.Client{ID: "page:" + c.ID}) {
		blocksdk.TooMany(w)
		return
	}
	s, err := e.signerBy(r.Context(), "pseudonym", tidy(body.Pseudonym))
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	q.order.Callback, q.order.Pseudonym = body.CallbackURL, tidy(body.Pseudonym)
	var known *holder
	switch {
	case s == nil:
	case q.fits(s.holder):
		q.order.Individual, known = s.individual, s.holder
	default:
		// It counts for the person, as it would if they were asked.
		q.order.Individual, q.unasked = s.individual, true
		slog.WarnContext(r.Context(), "a person's key signs only SHA2-256, and was asked for more", "client", c.ID, "hash_type", body.HashType)
	}
	if err := e.start(r.Context(), *c, q, known, nil); err != nil {
		e.refuse(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusCreated, pageStatus{SignatureID: q.id, Status: q.status, Code: q.code})
}

// jsonOnly keeps out the forms of other sites, which cannot send JSON.
func jsonOnly(w http.ResponseWriter, r *http.Request) bool {
	if kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(kind) != "application/json" {
		invalid(w, "the body has to be JSON")
		return false
	}
	return true
}

func (e *esignature) statusOnPage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SignatureID string `json:"signatureId"`
	}
	if !jsonOnly(w, r) || !blocksdk.Read(w, r, &body) {
		return
	}
	q, err := e.requestBy(r.Context(), `id = $1 AND kind = 'hash'`, body.SignatureID)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	if q == nil || q.order.Callback == "" {
		missing(w, "request of this page")
		return
	}
	s := pageStatus{SignatureID: q.id, Status: q.status}
	switch {
	case q.status == "waiting" && q.step == "finish":
		s.Status = "finishing"
	case q.status == "waiting":
		s.Code = q.code
	case q.status == "signed":
		s.Status = "done"
		u, err := url.Parse(q.order.Callback)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		to := u.Query()
		to.Set("signatureId", q.id)
		to.Set("nonce", q.nonce)
		to.Set("state", q.order.State)
		u.RawQuery = to.Encode()
		s.Goto = u.String()
	}
	blocksdk.Answer(w, http.StatusOK, s)
}
