package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
	"rsc.io/qr"
)

// share is a link by which whoever has it sees some fields of one record, for a
// time.
type share struct {
	ID        string     `json:"id"`
	Record    string     `json:"record"`
	Fields    []string   `json:"fields"`
	Note      string     `json:"note"`
	CreatedBy string     `json:"createdBy"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiresAt time.Time  `json:"expiresAt"`
	RevokedAt *time.Time `json:"revokedAt"`
	Opened    int        `json:"opened"`
	// Openers are who may open it, as in grants; nobody but them can then.
	Openers []string `json:"openers,omitempty"`
	// Agreement and Consent are what has to be in force each time it is opened.
	Agreement string `json:"agreement,omitempty"`
	Consent   string `json:"consent,omitempty"`
	URL       string `json:"url,omitempty"` // only once, when it is made
	QR        string `json:"qr,omitempty"`  // the same, as an SVG picture
}

// shareHash is what is kept of a link. Of one that not everybody may open it is
// made in another way: see the migration.
func shareHash(secret string, bound bool) []byte {
	if bound {
		secret = "bound:" + secret
	}
	hash := sha256.Sum256([]byte(secret))
	return hash[:]
}

// picture is a text as a QR code, in SVG so that it prints well at any size.
func picture(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	var path strings.Builder
	for y := range code.Size {
		for x := 0; x < code.Size; x++ {
			from := x
			for x < code.Size && code.Black(x, y) {
				x++
			}
			if x > from {
				fmt.Fprintf(&path, "M%d %dh%dv1h-%dz", from+4, y+4, x-from, x-from)
			}
		}
	}
	whole := code.Size + 8 // four empty ones around, as the standard wants
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><path fill="#fff" d="M0 0h%dv%dH0z"/><path fill="#000" d="%s"/></svg>`,
		whole, whole, whole, whole, path.String()), nil
}

const (
	shareColumns = `id::text, record_id::text, fields, note, created_by, created_at, expires_at, revoked_at, opened, openers, agreement, consent`
	maxShare     = 90 * 24 * time.Hour
)

func scanShare(d *database) func(pgx.CollectableRow) (share, error) {
	return func(row pgx.CollectableRow) (share, error) {
		var s share
		var fields []int
		err := row.Scan(&s.ID, &s.Record, &fields, &s.Note, &s.CreatedBy, &s.CreatedAt, &s.ExpiresAt, &s.RevokedAt, &s.Opened, &s.Openers, &s.Agreement, &s.Consent)
		s.Fields = fieldNames(d, fields)
		return s, err
	}
}

func (g *registries) listShares(r request) (any, error) {
	d, err := g.managed(r, g.DB(), lockNone)
	if err != nil {
		return nil, err
	}
	rows, err := g.DB().Query(r.Context(), `SELECT `+shareColumns+` FROM shares WHERE database_id = $1 ORDER BY created_at DESC LIMIT 500`, d.ID)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, scanShare(d))
	return map[string]any{"shares": all}, err
}

func (g *registries) createShare(r request) (any, error) {
	var body struct {
		Record string   `json:"record"`
		Fields []string `json:"fields"`
		Hours  int      `json:"hours"`
		Note   string   `json:"note"`
		// Openers are people and groups that are known here, and systems. Left
		// out, whoever has the link opens it.
		Openers   []string `json:"openers"`
		Agreement string   `json:"agreement"`
		Consent   string   `json:"consent"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	id, err := uuid.Parse(body.Record)
	switch {
	case err != nil:
		return nil, invalid("record is a record's number, a UUID")
	case len(body.Fields) == 0:
		return nil, invalid("fields says what is shown")
	case body.Hours < 1 || time.Duration(body.Hours)*time.Hour > maxShare:
		return nil, invalid("hours is how long the link works, up to 90 days")
	case len(body.Note) > 500:
		return nil, invalid("the note is too long")
	case body.Openers != nil && (len(body.Openers) == 0 || len(body.Openers) > 50):
		return nil, invalid("openers has 1 to 50; leave it out for whoever has the link")
	case (body.Agreement == "") != (body.Consent == "") || len(body.Agreement) > 200 || len(body.Consent) > 200:
		return nil, invalid("agreement and consent are the numbers of both at the Consent block")
	case body.Consent != "" && !g.consents.set():
		return nil, conflict("NO_CONSENT_BLOCK", "this block was not given a Consent block to ask, CONSENT_URL")
	case g.address == "":
		return nil, conflict("NO_ADDRESS", "the block was not told its own address, REGISTRIES_URL")
	}
	token := make([]byte, 32)
	_, _ = rand.Read(token) // never fails
	secret := base64.RawURLEncoding.EncodeToString(token)
	bound := body.Openers != nil || body.Consent != ""
	if body.Consent != "" {
		// Outside of the transaction, as the Consent block is asked: and only for a
		// record of a database that is the caller's.
		d, err := g.managed(r, g.DB(), lockNone)
		if err != nil {
			return nil, err
		}
		var here bool
		if err := g.DB().QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM records WHERE id = $1 AND database_id = $2)`, id.String(), d.ID).Scan(&here); err != nil {
			return nil, err
		}
		if !here {
			return nil, errNoRecord
		}
		if err := g.consentOfRecord(r, id.String(), body.Agreement, body.Consent); err != nil {
			return nil, err
		}
	}
	var out share
	err = pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		d, err := g.managed(r, tx, lockShare)
		if err != nil {
			return err
		}
		if !d.Sharing {
			return conflict("NO_SHARING", "the database's records are not shared by links")
		}
		s, err := named{Fields: body.Fields}.bind(d.fields)
		if err != nil {
			return err
		}
		for _, f := range s.Fields {
			if d.fields[f].Secret {
				return invalid("a secret is not shared")
			}
		}
		for _, who := range body.Openers {
			kind, id, _ := strings.Cut(who, ":")
			var there bool
			if holder, ok := holders[kind+":"]; !ok || kind+":" == prefixStaff {
				return invalid("openers are person:<id>, group:<id> or client:<the id of a key>")
			} else if err := tx.QueryRow(r.Context(), holder.there, id).Scan(&there); err != nil {
				return err
			} else if !there {
				return missing(holder.what)
			}
		}
		rows, err := tx.Query(r.Context(), `INSERT INTO shares (hash, database_id, record_id, fields, note, created_by, expires_at, openers, agreement, consent)
			SELECT $1, $2, id, $4, $5, $6, now() + make_interval(hours => $7), $8, $9, $10 FROM records WHERE id = $3 AND database_id = $2 AND archived_at IS NULL
			RETURNING `+shareColumns, shareHash(secret, bound), d.ID, id.String(), s.Fields, body.Note, r.name, body.Hours, body.Openers, body.Agreement, body.Consent)
		if err != nil {
			return err
		}
		if out, err = pgx.CollectExactlyOneRow(rows, scanShare(d)); errors.Is(err, pgx.ErrNoRows) {
			return errNoRecord
		} else if err != nil {
			return err
		}
		e := r.entry(d.ID, "share.create", map[string]any{"share": out.ID, "hours": body.Hours})
		e.record, e.fields = out.Record, s.Fields
		return g.write(r.Context(), tx, e)
	})
	if err != nil {
		return nil, err
	}
	out.URL = g.address + "/share/" + secret
	if out.QR, err = picture(out.URL); err != nil {
		return nil, err
	}
	return status{http.StatusCreated, out}, nil
}

func (g *registries) revokeShare(r request) (any, error) {
	id := r.param("id")
	err := g.change(r, "share.revoke", map[string]any{"share": id}, func(tx pgx.Tx, d *database) error {
		tag, err := tx.Exec(r.Context(), `UPDATE shares SET revoked_at = now() WHERE id::text = $1 AND database_id = $2 AND revoked_at IS NULL`, id, d.ID)
		if err == nil && tag.RowsAffected() == 0 {
			err = missing("link")
		}
		return err
	})
	return status{code: http.StatusNoContent}, err
}

var sharePage = template.Must(template.New("share").Parse(`<!doctype html>
<html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex">
<title>{{.Title}}</title><style>
body{font:16px/1.5 system-ui,sans-serif;margin:0;background:#f4f5f7;color:#1c2430}
main{position:relative;overflow:hidden;max-width:640px;margin:48px auto;padding:32px;background:#fff;border-radius:12px}
h1{font-size:22px;margin:0 0 4px}p{color:#5b6573;margin:0 0 24px}
dl{margin:0}dt{color:#5b6573;font-size:14px;margin-top:16px}dd{margin:0;overflow-wrap:anywhere;white-space:pre-wrap}
.mark{position:absolute;inset:-50% -50%;transform:rotate(-24deg);display:flex;flex-wrap:wrap;gap:56px 48px;align-content:center;font-size:13px;opacity:.13;pointer-events:none;user-select:none;-webkit-print-color-adjust:exact;print-color-adjust:exact}
@media(max-width:700px){main{margin:0;border-radius:0}}
@media(prefers-color-scheme:dark){body{background:#12161c;color:#e8ebef}main{background:#1b2129}p,dt{color:#a3adba}}
</style></head><body><main><h1>{{.Title}}</h1><p>{{.About}}</p>
{{if .Lines}}<dl>{{range .Lines}}<dt>{{.Name}}</dt><dd>{{.Value}}</dd>{{end}}</dl>{{end}}{{if .Mark}}<div class="mark" aria-hidden="true">{{range .Mark}}<span>{{.}}</span>{{end}}</div>{{end}}</main></body></html>`))

type shareLine struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type sharePageData struct {
	Lang, Title, About string
	Lines              []shareLine
	Mark               []string
}

// consentOfRecord checks that a consent is in force and is that of whom a record
// is about.
func (g *registries) consentOfRecord(r request, record, agreement, consent string) error {
	about, err := g.aboutWhom(r.Context(), record)
	if err != nil {
		return err
	}
	for _, number := range about {
		if ok, err := g.consents.holds(r.Context(), consent, agreement, number); ok || err != nil {
			return err
		}
	}
	return errNoConsent
}

// aboutWhom are the numbers of the people whom a record is about.
func (g *registries) aboutWhom(ctx context.Context, record string) ([]string, error) {
	var out []string
	err := pgx.BeginFunc(ctx, g.DB(), func(tx pgx.Tx) error {
		var of int64
		if err := tx.QueryRow(ctx, `SELECT database_id FROM records WHERE id = $1`, record).Scan(&of); errors.Is(err, pgx.ErrNoRows) {
			return errNoRecord
		} else if err != nil {
			return err
		}
		d, err := g.load(ctx, tx, "id", of, lockNone)
		if err != nil || d == nil {
			return err
		}
		vault, err := g.vault(d.ID, d.sealed)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+recordColumns+` FROM records r WHERE r.id = $1`, record)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, scanStored)
		if err != nil || len(found) == 0 {
			return err
		}
		plain, err := vault.opened(d, record, found[0].Data)
		if err != nil {
			return err
		}
		for p := range valuesOf(d.fields) {
			if v := text(value(plain, p.ids)); p.PersonalDataID && v != "" {
				out = append(out, v)
			}
		}
		return nil
	})
	return out, err
}

// opened is what a link shows.
type opened struct {
	Name  string      `json:"name"`
	Until time.Time   `json:"until"`
	Lines []shareLine `json:"fields"`
	id    string
}

// errDead is a link that does not work, or is not for whoever has it: the two
// are told apart to nobody.
var errDead = problem{status: http.StatusNotFound, code: "NOT_FOUND", message: "the link does not work"}

// open reads what a link shows and notes that it did. subjects are who opens it, as
// in grants.
func (g *registries) open(r request, subjects []string) (*opened, error) {
	secret := r.param("token")
	var record, agreement, consent string
	const works = ` s.revoked_at IS NULL AND s.expires_at > now() AND (s.openers IS NULL OR s.openers && $3) AND r.id = s.record_id AND r.archived_at IS NULL
		AND d.id = s.database_id AND d.sharing AND d.deleted_at IS NULL`
	hashes := [2][]byte{shareHash(secret, false), shareHash(secret, true)}
	if subjects == nil {
		subjects = []string{}
	}
	err := g.DB().QueryRow(r.Context(), `SELECT s.record_id::text, s.agreement, s.consent FROM shares s, records r, databases d WHERE s.hash IN ($1, $2) AND`+works,
		hashes[0], hashes[1], subjects).Scan(&record, &agreement, &consent)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errDead
	}
	if err != nil {
		return nil, err
	}
	if consent != "" {
		// Asked each time: whoever takes their consent back closes the link.
		if err := g.consentOfRecord(r, record, agreement, consent); errors.Is(err, errNoConsent) {
			return nil, errDead
		} else if err != nil {
			return nil, err
		}
	}
	var out opened
	return &out, pgx.BeginFunc(r.Context(), g.DB(), func(tx pgx.Tx) error {
		var of int64
		var fields []int
		err := tx.QueryRow(r.Context(), `UPDATE shares s SET opened = opened + 1 FROM records r, databases d WHERE s.hash IN ($1, $2) AND`+works+`
			RETURNING s.id::text, s.record_id::text, s.database_id, s.fields, s.expires_at`, hashes[0], hashes[1], subjects).Scan(&out.id, &record, &of, &fields, &out.Until)
		if errors.Is(err, pgx.ErrNoRows) {
			return errDead
		}
		if err != nil {
			return err
		}
		d, err := g.load(r.Context(), tx, "id", of, lockNone)
		if err != nil {
			return err
		}
		u, err := g.inside(r, tx, d, "read")
		if err != nil {
			return err
		}
		if fields == nil {
			fields = []int{}
		}
		u.view = scope{Fields: fields}.of(u.root, false)
		u.service.Name, u.consent = "share", consent
		u.by["share"] = out.id
		if u.actor == "link" {
			u.actor = "link:" + out.id
		}
		var a args
		where := `r.id = ` + a.add(record)
		found, err := g.find(u, a, []string{where}, "", 1, "")
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return errDead
		}
		shown, err := render(u.view, found[0].Data, nil)
		if err != nil {
			return err
		}
		out.Name, out.Lines = d.Name, []shareLine{}
		for _, c := range columns(u.view) {
			v := cellOf(c, shown)
			if v == nil {
				continue
			}
			line := shareLine{c.Title, text(v)}
			if line.Name == "" {
				line.Name = c.name
			}
			if i := slices.IndexFunc(c.Catalog, func(one Choice) bool { return one.Value == line.Value }); i >= 0 {
				line.Value = c.Catalog[i].Label
			}
			out.Lines = append(out.Lines, line)
		}
		return g.wasRead(u, "read", []string{record}, u.told(), nil)
	})
}

// readShare is a link for whoever signed in, or a system for the person who is
// there: also one that not everybody may open.
func (g *registries) readShare(r request) (any, error) {
	subjects := append(r.known.subjects(), r.subject)
	if id, is := strings.CutPrefix(r.subject, prefixClient); is && r.reader != "" {
		// Only a system that was given rights for its staff says who they are.
		var trusted bool
		if err := g.DB().QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM grants g JOIN shares s ON s.database_id = g.database_id WHERE s.hash = $1 AND g.subject = $2)`,
			shareHash(r.param("token"), true), prefixStaff+id).Scan(&trusted); err != nil {
			return nil, err
		}
		if trusted {
			who, err := g.someone(r.Context(), g.DB(), byUserName, r.reader)
			if err != nil {
				return nil, err
			}
			subjects = append(subjects, who.subjects()...)
		}
	}
	return g.open(r, subjects)
}

// openShare is the page that a link shows.
func (g *registries) openShare(w http.ResponseWriter, req *http.Request) {
	r := request{req, w, caller{actor: "link", name: "Shared link"}}
	secret := r.param("token")
	if !g.within(r, "link", `SELECT id::text FROM shares WHERE hash = ANY ($1)`, [][]byte{shareHash(secret, false), shareHash(secret, true)}) {
		return
	}
	english := strings.HasPrefix(strings.ToLower(req.Header.Get("Accept-Language")), "en")
	say := func(mn, en string) string {
		if english {
			return en
		}
		return mn
	}
	page := sharePageData{Lang: say("mn", "en")}
	code := http.StatusOK
	made, err := g.open(r, nil)
	var p problem
	switch {
	case errors.As(err, &p) && p.status == http.StatusNotFound:
		code = p.status
		page.Title = say("Холбоос хүчингүй", "The link does not work")
		page.About = say("Хугацаа нь дууссан, цуцлагдсан, эсвэл зөвхөн тодорхой хүмүүст зориулагдсан байна. Илгээсэн хүнээс лавлана уу.",
			"It has run out, was withdrawn, or is only for certain people. Ask whoever sent it.")
	case errors.As(err, &p) && p.status == http.StatusServiceUnavailable:
		code = p.status
		page.Title = say("Түр боломжгүй байна", "Not available now")
		page.About = say("Дараа дахин оролдоно уу.", "Try again later.")
	case err != nil:
		blocksdk.Broken(w, req, err)
		return
	default:
		until := made.Until.Format("2006-01-02 15:04")
		page.Title, page.Lines = made.Name, made.Lines
		page.About = say("Холбоос "+until+" UTC хүртэл хүчинтэй.", "The link works until "+until+" UTC.")
		// On paper and on a picture of the screen it says which link it is from.
		page.Mark = slices.Repeat([]string{made.id[:8] + " · " + time.Now().UTC().Format("2006-01-02 15:04") + " UTC"}, 60)
	}
	var out bytes.Buffer
	if err := sharePage.Execute(&out, page); err != nil {
		blocksdk.Broken(w, req, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(out.Bytes())
}
