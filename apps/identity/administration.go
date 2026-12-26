package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

// readEvent says what an event was about. The person is named as the caller
// knows them; a system that does not know them is told that there is no such event.
func (i *identity) readEvent(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var e struct {
		ID         string    `json:"id"`
		Type       string    `json:"type"`
		At         time.Time `json:"at"`
		Attributes []string  `json:"attributes"`
		Subjects   []knownAs `json:"subjects"`
	}
	var person string
	var detail struct {
		Attributes []string `json:"attributes"`
	}
	err := i.DB().QueryRow(r.Context(), `SELECT id::text, action, at, detail, person_id::text FROM history h WHERE id::text = $1 AND action = ANY($2)
		AND EXISTS (SELECT FROM relations WHERE person_id = h.person_id AND system_id = $3)`, chi.URLParam(r, "id"), options().Events, c.ID).
		Scan(&e.ID, &e.Type, &e.At, &detail, &person)
	if errors.Is(err, pgx.ErrNoRows) {
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such event of yours")
		return
	}
	e.Attributes = append([]string{}, detail.Attributes...)
	if err == nil {
		var rows pgx.Rows
		if rows, err = i.DB().Query(r.Context(), `SELECT relying_party FROM relations WHERE person_id = $1 AND system_id = $2 ORDER BY relying_party`, person, c.ID); err == nil {
			e.Subjects, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (knownAs, error) {
				var k knownAs
				err := row.Scan(&k.RelyingPartyID)
				k.Subject = i.subject(person, c.ID, k.RelyingPartyID)
				return k, err
			})
		}
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, e)
}

// knownAs is a person as one of the caller's relying parties knows them. It is ”
// for verifications, which are the system's own.
type knownAs struct {
	RelyingPartyID string `json:"relyingPartyId"`
	Subject        string `json:"subject"`
}

func (i *identity) personBy(ctx context.Context, individual string) (string, error) {
	individual = strings.TrimSpace(individual)
	var id string
	err := i.DB().QueryRow(ctx, `SELECT id::text FROM people WHERE national_print = $1
		UNION SELECT person_id::text FROM virtual_ids WHERE print = $2
		UNION SELECT person_id::text FROM aliases WHERE print = $3 AND revoked_at IS NULL LIMIT 1`,
		i.print("national", individual), i.print("virtual", individual), i.print("alias", tidyAlias(individual))).Scan(&id)
	return id, err
}

// setStatus disables an identity, for a person who died or is missing, and puts
// one back. While it is disabled nobody is verified by it.
func (i *identity) setStatus(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		IndividualID string `json:"individualId"`
		Status       string `json:"status"`
		Evidence     string `json:"evidence"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	event := map[string]string{"disabled": eventDisabled, "active": eventEnabled}[body.Status]
	if event == "" || !length(strings.TrimSpace(body.Evidence), 200) {
		invalid(w, "status is active or disabled, and evidence names the decision it follows, in at most 200 characters")
		return
	}
	person, err := i.personBy(r.Context(), body.IndividualID)
	if err == nil {
		err = pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), `UPDATE people SET disabled_at = CASE WHEN $2 THEN now() END WHERE id = $1 AND (disabled_at IS NULL) = $2`, person, event == eventDisabled)
			if err != nil || tag.RowsAffected() == 0 {
				return err // it is so already
			}
			if event == eventDisabled {
				if err := i.endSessions(r.Context(), tx, "", `s.person_id = $1`, person); err != nil {
					return err
				}
			}
			if err := i.note(r.Context(), tx, person, c.Actor(), event, map[string]any{"evidence": strings.TrimSpace(body.Evidence)}); err != nil {
				return err
			}
			return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: event, Target: "person:" + person})
		})
	}
	ended(w, r, err)
}

// readHistory is for those who investigate a case. That they looked is in the
// audit log, and in the history itself, which the person can read.
func (i *identity) readHistory(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		IndividualID string `json:"individualId"`
		Reason       string `json:"reason"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	if !length(strings.TrimSpace(body.Reason), 200) {
		invalid(w, "reason is why the history is read, in at most 200 characters")
		return
	}
	person, err := i.personBy(r.Context(), body.IndividualID)
	if err == nil {
		err = pgx.BeginFunc(r.Context(), i.DB(), func(tx pgx.Tx) error {
			if err := i.note(r.Context(), tx, person, c.Actor(), "history.read", map[string]any{"reason": strings.TrimSpace(body.Reason)}); err != nil {
				return err
			}
			return blocksdk.Audit(r.Context(), tx, blocksdk.Entry{Actor: c.Actor(), Action: "history.read", Target: "person:" + person})
		})
	}
	var lines []historyLine
	if err == nil {
		lines, err = i.historyOf(r.Context(), person)
	}
	if err != nil {
		ended(w, r, err)
		return
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"history": lines})
}
