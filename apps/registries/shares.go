package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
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
	URL       string     `json:"url,omitempty"` // only once, when it is made
}

const (
	shareColumns = `id::text, record_id::text, fields, note, created_by, created_at, expires_at, revoked_at, opened`
	maxShare     = 90 * 24 * time.Hour
)

func scanShare(d *database) func(pgx.CollectableRow) (share, error) {
	return func(row pgx.CollectableRow) (share, error) {
		var s share
		var fields []int
		err := row.Scan(&s.ID, &s.Record, &fields, &s.Note, &s.CreatedBy, &s.CreatedAt, &s.ExpiresAt, &s.RevokedAt, &s.Opened)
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
	case g.address == "":
		return nil, conflict("NO_ADDRESS", "the block was not told its own address, REGISTRIES_URL")
	}
	token := make([]byte, 32)
	_, _ = rand.Read(token) // never fails
	secret := base64.RawURLEncoding.EncodeToString(token)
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
		hash := sha256.Sum256([]byte(secret))
		rows, err := tx.Query(r.Context(), `INSERT INTO shares (hash, database_id, record_id, fields, note, created_by, expires_at)
			SELECT $1, $2, id, $4, $5, $6, now() + make_interval(hours => $7) FROM records WHERE id = $3 AND database_id = $2 AND archived_at IS NULL
			RETURNING `+shareColumns, hash[:], d.ID, id.String(), s.Fields, body.Note, r.name, body.Hours)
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
main{max-width:640px;margin:48px auto;padding:32px;background:#fff;border-radius:12px}
h1{font-size:22px;margin:0 0 4px}p{color:#5b6573;margin:0 0 24px}
dl{margin:0}dt{color:#5b6573;font-size:14px;margin-top:16px}dd{margin:0;overflow-wrap:anywhere;white-space:pre-wrap}
@media(max-width:700px){main{margin:0;border-radius:0}}
@media(prefers-color-scheme:dark){body{background:#12161c;color:#e8ebef}main{background:#1b2129}p,dt{color:#a3adba}}
</style></head><body><main><h1>{{.Title}}</h1><p>{{.About}}</p>
{{if .Lines}}<dl>{{range .Lines}}<dt>{{.Name}}</dt><dd>{{.Value}}</dd>{{end}}</dl>{{end}}</main></body></html>`))

type shareLine struct{ Name, Value string }

type sharePageData struct {
	Lang, Title, About string
	Lines              []shareLine
}

// openShare is the page that a link shows.
func (g *registries) openShare(w http.ResponseWriter, req *http.Request) {
	r := request{req, w, caller{actor: "link", name: "Shared link"}}
	hash := sha256.Sum256([]byte(r.param("token")))
	if !g.within(r, "link", `SELECT id::text FROM shares WHERE hash = $1`, hash[:]) {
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
	err := pgx.BeginFunc(req.Context(), g.DB(), func(tx pgx.Tx) error {
		var id, record string
		var of int64
		var fields []int
		var until time.Time
		err := tx.QueryRow(req.Context(), `UPDATE shares s SET opened = opened + 1 FROM records r, databases d WHERE s.hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now()
			AND r.id = s.record_id AND r.archived_at IS NULL AND d.id = s.database_id AND d.sharing AND d.deleted_at IS NULL
			RETURNING s.id::text, s.record_id::text, s.database_id, s.fields, s.expires_at`, hash[:]).Scan(&id, &record, &of, &fields, &until)
		if errors.Is(err, pgx.ErrNoRows) {
			code = http.StatusNotFound
			page.Title = say("Холбоос хүчингүй", "The link does not work")
			page.About = say("Хугацаа нь дууссан, эсвэл цуцлагдсан байна. Илгээсэн хүнээс шинээр авна уу.", "It has run out or was withdrawn. Ask whoever sent it for a new one.")
			return nil
		}
		if err != nil {
			return err
		}
		d, err := g.load(req.Context(), tx, "id", of, lockNone)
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
		u.actor, u.service.Name = "link:"+id, "share"
		var a args
		where := `r.id = ` + a.add(record)
		found, err := g.find(u, a, []string{where}, "", 1, "")
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return errNoRecord
		}
		shown, err := render(u.view, found[0].Data, nil)
		if err != nil {
			return err
		}
		page.Title = d.Name
		page.About = say("Холбоос "+until.Format("2006-01-02 15:04")+" UTC хүртэл хүчинтэй.", "The link works until "+until.Format("2006-01-02 15:04")+" UTC.")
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
			page.Lines = append(page.Lines, line)
		}
		return g.wasRead(u, "read", []string{record}, u.told(), nil)
	})
	if err != nil {
		blocksdk.Broken(w, req, err)
		return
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
