package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (r request) individualBody() (Individual, error) {
	var body struct {
		Individual *Individual `json:"individual"`
	}
	if err := r.read(&body); err != nil {
		return Individual{}, err
	}
	if body.Individual == nil {
		return Individual{}, invalid("the body has no individual")
	}
	i := *body.Individual
	if len(i.ExternalID) > 500 || len(i.ExternalIDType) > 200 || len(i.IdentityProviderID) > 200 {
		return Individual{}, invalid("an external id has at most 500 characters, its type and provider 200")
	}
	return i, nil
}

// externalFingerprint is nil for a person without an external id: two of those are not
// known to be the same.
func (c *consent) externalFingerprint(i Individual) []byte {
	if i.ExternalID == "" {
		return nil
	}
	raw, _ := json.Marshal([]string{i.IdentityProviderID, i.ExternalIDType, i.ExternalID})
	return c.Fingerprint(raw)
}

func (c *consent) sealIndividual(i Individual) ([]byte, error) {
	raw, err := json.Marshal(Individual{ExternalID: i.ExternalID, ExternalIDType: i.ExternalIDType, IdentityProviderID: i.IdentityProviderID})
	return c.Seal(raw, "individual:"+i.ID), err
}

func (c *consent) openIndividual(id string, sealed []byte) (Individual, error) {
	var i Individual
	raw, err := c.Open(sealed, "individual:"+id)
	if err == nil {
		err = json.Unmarshal(raw, &i)
	}
	i.ID = id
	return i, err
}

// createIndividual gives the same person the same id: asking again, with the
// same external id, is how a system finds somebody.
func (c *consent) createIndividual(r request) (any, error) {
	i, err := r.individualBody()
	if err != nil {
		return nil, err
	}
	i.ID = uuid.NewString()
	fingerprint := c.externalFingerprint(i)
	sealed, err := c.sealIndividual(i)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `INSERT INTO individuals (id, sealed, fingerprint) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, i.ID, sealed, fingerprint)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return tx.QueryRow(r.Context(), `SELECT id::text FROM individuals WHERE fingerprint = $1`, fingerprint).Scan(&i.ID)
		}
		return blocksdk.Audit(r.Context(), tx, r.entry("individual.create", "individual:"+i.ID, nil))
	})
	return map[string]any{"individual": i}, err
}

func (c *consent) individualByID(ctx context.Context, q querier, id string) (Individual, error) {
	var sealed []byte
	err := q.QueryRow(ctx, `SELECT sealed FROM individuals WHERE id = $1`, id).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return Individual{}, missing("individual")
	}
	if err != nil {
		return Individual{}, err
	}
	return c.openIndividual(id, sealed)
}

func (c *consent) readIndividual(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	i, err := c.individualByID(r.Context(), c.DB(), id)
	return map[string]any{"individual": i}, err
}

// updateIndividual changes who the person is elsewhere, until they have
// consented to something: after that it would hand their consents to another.
func (c *consent) updateIndividual(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	i, err := r.individualBody()
	if err != nil {
		return nil, err
	}
	i.ID = id
	sealed, err := c.sealIndividual(i)
	if err != nil {
		return nil, err
	}
	fingerprint := c.externalFingerprint(i)
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		var same, consented, taken bool
		err := tx.QueryRow(r.Context(), `SELECT i.fingerprint IS NOT DISTINCT FROM $2 FROM individuals i WHERE i.id = $1 FOR UPDATE`, id, fingerprint).Scan(&same)
		if errors.Is(err, pgx.ErrNoRows) {
			return missing("individual")
		}
		if err != nil || same {
			return err
		}
		// After the lock, so that a consent given meanwhile is seen.
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM records WHERE individual_id = $1),
			EXISTS (SELECT 1 FROM individuals WHERE fingerprint = $2)`, id, fingerprint).Scan(&consented, &taken); err != nil {
			return err
		}
		if consented {
			return conflict("HAS_RECORDS", "the individual has consent records, which would become somebody else's")
		}
		if taken {
			return conflict("DUPLICATE", "another individual has this external id")
		}
		if _, err := tx.Exec(r.Context(), `UPDATE individuals SET sealed = $2, fingerprint = $3 WHERE id = $1`, id, sealed, fingerprint); err != nil {
			return err
		}
		return blocksdk.Audit(r.Context(), tx, r.entry("individual.update", "individual:"+id, nil))
	})
	return map[string]any{"individual": i}, err
}

func (c *consent) listIndividuals(r request) (any, error) {
	offset, limit, err := r.page()
	if err != nil {
		return nil, err
	}
	rows, err := c.DB().Query(r.Context(), `SELECT id::text, sealed FROM individuals ORDER BY created_at, id OFFSET $1 LIMIT $2`, offset, limit)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Individual, error) {
		var id string
		var sealed []byte
		if err := row.Scan(&id, &sealed); err != nil {
			return Individual{}, err
		}
		return c.openIndividual(id, sealed)
	})
	return map[string]any{"individuals": all}, err
}

type notification struct {
	Enabled *bool `json:"enabled"`
}

func (c *consent) readNotification(r request) (any, error) {
	id, err := r.individual()
	if err != nil {
		return nil, err
	}
	enabled, err := c.notifies(r.Context(), c.DB(), id)
	return map[string]any{"notification": notification{&enabled}}, err
}

func (c *consent) notifies(ctx context.Context, q querier, individual string) (enabled bool, err error) {
	err = q.QueryRow(ctx, `SELECT notify FROM individuals WHERE id = $1`, individual).Scan(&enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		err = missing("individual")
	}
	return enabled, err
}

func (c *consent) setNotification(r request) (any, error) {
	id, err := r.individual()
	if err != nil {
		return nil, err
	}
	var body struct {
		Notification notification `json:"notification"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Notification.Enabled == nil {
		return nil, invalid("notification.enabled must be true or false")
	}
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `UPDATE individuals SET notify = $2 WHERE id = $1`, id, *body.Notification.Enabled)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return missing("individual")
		}
		return blocksdk.Audit(r.Context(), tx, r.entry("individual.notification", "individual:"+id, map[string]any{"enabled": *body.Notification.Enabled}))
	})
	return body, err
}
