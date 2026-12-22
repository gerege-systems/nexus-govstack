package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

type policyAnswer struct {
	Policy   *Policy   `json:"policy"`
	Revision *Revision `json:"revision"`
}

type agreementAnswer struct {
	DataAgreement *DataAgreement `json:"dataAgreement"`
	Revision      *Revision      `json:"revision"`
}

// newPolicy keeps a policy and returns its id and that of its revision.
func (c *consent) newPolicy(ctx context.Context, tx pgx.Tx, by caller, p Policy) (id, revision int64, err error) {
	if err := p.validate(); err != nil {
		return 0, 0, err
	}
	p.ID = ""
	if err := tx.QueryRow(ctx, `INSERT INTO policies DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		return 0, 0, err
	}
	revision, err = c.revisePolicy(ctx, tx, by, id, actionCreate, p)
	return id, revision, err
}

func (c *consent) revisePolicy(ctx context.Context, tx pgx.Tx, by caller, id int64, action string, p Policy) (int64, error) {
	objectID := strconv.FormatInt(id, 10)
	revision, err := c.revise(ctx, tx, by, "", schemaPolicy, objectID, action, p)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `UPDATE policies SET revision_id = $2, deleted_at = CASE WHEN $3 THEN now() END WHERE id = $1`, id, revision, action == actionDelete); err != nil {
		return 0, err
	}
	return revision, blocksdk.Audit(ctx, tx, by.entry("policy."+action, "policy:"+objectID, map[string]any{"revision": revision}))
}

func (c *consent) createPolicy(r request) (any, error) {
	var body struct {
		Policy *Policy `json:"policy"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Policy == nil {
		return nil, invalid("the body has no policy")
	}
	var id, revision int64
	if err := pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) (err error) {
		id, revision, err = c.newPolicy(r.Context(), tx, r.caller, *body.Policy)
		return err
	}); err != nil {
		return nil, err
	}
	return c.policyAt(r.Context(), c.DB(), id, revision)
}

// policyAt is a policy as it was in a revision; 0 is the latest.
func (c *consent) policyAt(ctx context.Context, q querier, id, revision int64) (policyAnswer, error) {
	if revision == 0 {
		err := q.QueryRow(ctx, `SELECT revision_id FROM policies WHERE id = $1`, id).Scan(&revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return policyAnswer{}, missing("policy")
		}
		if err != nil {
			return policyAnswer{}, err
		}
	}
	v, err := revisionOf(ctx, q, revision, schemaPolicy, strconv.FormatInt(id, 10))
	if err != nil {
		return policyAnswer{}, err
	}
	p, err := v.policy()
	return policyAnswer{p, v}, err
}

func (c *consent) readPolicy(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	revision, err := optionalNumber(r.query("revisionId"), "revisionId")
	if err != nil {
		return nil, err
	}
	return c.policyAt(r.Context(), c.DB(), id, revision)
}

// lockPolicy keeps a policy as it is until the transaction ends.
func lockPolicy(ctx context.Context, tx pgx.Tx, id int64) error {
	var deleted bool
	err := tx.QueryRow(ctx, `SELECT deleted_at IS NOT NULL FROM policies WHERE id = $1 FOR UPDATE`, id).Scan(&deleted)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return missing("policy")
	case err == nil && deleted:
		return conflict("DELETED", "the policy was deleted")
	}
	return err
}

func (c *consent) updatePolicy(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	var body struct {
		Policy *Policy `json:"policy"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Policy == nil {
		return nil, invalid("the body has no policy")
	}
	if err := body.Policy.validate(); err != nil {
		return nil, err
	}
	body.Policy.ID = ""
	var answer policyAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		if err := lockPolicy(r.Context(), tx, id); err != nil {
			return err
		}
		if answer, err = c.policyAt(r.Context(), tx, id, 0); err != nil {
			return err
		}
		now := *answer.Policy
		now.ID = ""
		if reflect.DeepEqual(now, *body.Policy) {
			return nil // nothing to keep
		}
		revision, err := c.revisePolicy(r.Context(), tx, r.caller, id, actionUpdate, *body.Policy)
		if err != nil {
			return err
		}
		answer, err = c.policyAt(r.Context(), tx, id, revision)
		return err
	})
	return answer, err
}

func (c *consent) deletePolicy(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	var last policyAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		if err := lockPolicy(r.Context(), tx, id); err != nil {
			return err
		}
		var used bool
		if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM agreements WHERE policy_id = $1 AND terminated_at IS NULL)`, id).Scan(&used); err != nil {
			return err
		}
		if used {
			return conflict("IN_USE", "an agreement refers to the policy")
		}
		if last, err = c.policyAt(r.Context(), tx, id, 0); err != nil {
			return err
		}
		last.Policy.ID = ""
		revision, err := c.revisePolicy(r.Context(), tx, r.caller, id, actionDelete, *last.Policy)
		if err != nil {
			return err
		}
		last, err = c.policyAt(r.Context(), tx, id, revision)
		return err
	})
	return map[string]any{"revision": last.Revision}, err
}

func (c *consent) policyRevisions(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	offset, limit, err := r.page()
	if err != nil {
		return nil, err
	}
	now, err := c.policyAt(r.Context(), c.DB(), id, 0)
	if err != nil {
		return nil, err
	}
	all, err := revisionsWhere(r.Context(), c.DB(), `v.schema_name = $1 AND v.object_id = $2 ORDER BY v.id DESC OFFSET $3 LIMIT $4`,
		schemaPolicy, now.Policy.ID, offset, limit)
	return map[string]any{"policy": now.Policy, "revisions": all}, err
}

func (c *consent) listPolicies(r request) (any, error) {
	offset, limit, err := r.page()
	if err != nil {
		return nil, err
	}
	all, err := revisionsWhere(r.Context(), c.DB(), `v.id IN (SELECT revision_id FROM policies WHERE deleted_at IS NULL ORDER BY id OFFSET $1 LIMIT $2)
		ORDER BY v.object_id::bigint`, offset, limit)
	if err != nil {
		return nil, err
	}
	policies := make([]*Policy, len(all))
	for i, v := range all {
		if policies[i], err = v.policy(); err != nil {
			return nil, err
		}
	}
	return map[string]any{"policies": policies}, nil
}

type agreementRow struct {
	Revision   int64
	Active     bool
	Draft      bool
	Terminated bool
}

// lockAgreement keeps an agreement as it is until the transaction ends. strength
// is UPDATE for a change of it, SHARE for a record that refers to it.
func lockAgreement(ctx context.Context, tx pgx.Tx, id int64, strength string) (agreementRow, error) {
	rows, err := tx.Query(ctx, `SELECT revision_id, active, draft, terminated_at IS NOT NULL FROM agreements WHERE id = $1 FOR `+strength, id)
	if err != nil {
		return agreementRow{}, err
	}
	row, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[agreementRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return row, missing("data agreement")
	}
	return row, err
}

// choosePolicy puts the policy that the agreement names into it: the revision
// it asks for, or the latest; a policy without an id is a new one.
func (c *consent) choosePolicy(ctx context.Context, tx pgx.Tx, by caller, a *DataAgreement) (int64, error) {
	if a.Policy == nil {
		return 0, invalid("an agreement needs a policy: the id of one, or a new one")
	}
	var id, revision int64
	var err error
	if a.Policy.ID == "" {
		id, revision, err = c.newPolicy(ctx, tx, by, *a.Policy)
	} else {
		if id, err = number(a.Policy.ID, "the policy's id"); err != nil {
			return 0, err
		}
		if revision, err = optionalNumber(a.PolicyRevision, "policyRevision"); err != nil {
			return 0, err
		}
		err = lockPolicy(ctx, tx, id)
	}
	if err != nil {
		return 0, err
	}
	chosen, err := c.policyAt(ctx, tx, id, revision)
	if err != nil {
		return 0, err
	}
	a.Policy, a.PolicyRevision = chosen.Policy, chosen.Revision.ID
	return id, nil
}

func (c *consent) reviseAgreement(ctx context.Context, tx pgx.Tx, by caller, id int64, action string, a DataAgreement) (agreementAnswer, error) {
	objectID := strconv.FormatInt(id, 10)
	a.ID = ""
	revision, err := c.revise(ctx, tx, by, "", schemaAgreement, objectID, action, a)
	if err != nil {
		return agreementAnswer{}, err
	}
	policy, err := number(a.Policy.ID, "the policy's id")
	if err != nil {
		return agreementAnswer{}, err
	}
	draft := a.Lifecycle.Name == "Draft"
	if _, err := tx.Exec(ctx, `UPDATE agreements SET policy_id = $2, revision_id = $3, active = $4, draft = $5,
		terminated_at = CASE WHEN $6 THEN now() END WHERE id = $1`, id, policy, revision, a.Active, draft, action == actionDelete); err != nil {
		return agreementAnswer{}, err
	}
	if err := blocksdk.Audit(ctx, tx, by.entry("data-agreement."+action, "data-agreement:"+objectID, map[string]any{"revision": revision})); err != nil {
		return agreementAnswer{}, err
	}
	if !draft {
		if err := c.Broadcast(ctx, tx, blocksdk.PermWebhooks, eventAgreement, map[string]any{
			"dataAgreementId": objectID, "revisionId": strconv.FormatInt(revision, 10), "change": action, "active": a.Active}); err != nil {
			return agreementAnswer{}, err
		}
		if action != actionCreate && *a.NotifyIndividuals {
			if _, err := tx.Exec(ctx, `INSERT INTO notices (revision_id, agreement_id, change) VALUES ($1, $2, $3)`, revision, id, action); err != nil {
				return agreementAnswer{}, err
			}
		}
	}
	return c.agreementAt(ctx, tx, id, revision)
}

// agreementAt is an agreement as it was in a revision; 0 is the latest.
func (c *consent) agreementAt(ctx context.Context, q querier, id, revision int64) (agreementAnswer, error) {
	if revision == 0 {
		err := q.QueryRow(ctx, `SELECT revision_id FROM agreements WHERE id = $1`, id).Scan(&revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return agreementAnswer{}, missing("data agreement")
		}
		if err != nil {
			return agreementAnswer{}, err
		}
	}
	v, err := revisionOf(ctx, q, revision, schemaAgreement, strconv.FormatInt(id, 10))
	if err != nil {
		return agreementAnswer{}, err
	}
	a, err := v.agreement()
	return agreementAnswer{a, v}, err
}

func (r request) agreement() (*DataAgreement, error) {
	var body struct {
		DataAgreement *DataAgreement `json:"dataAgreement"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.DataAgreement == nil {
		return nil, invalid("the body has no dataAgreement")
	}
	return body.DataAgreement, body.DataAgreement.validate()
}

func (c *consent) createAgreement(r request) (any, error) {
	a, err := r.agreement()
	if err != nil {
		return nil, err
	}
	var answer agreementAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		policy, err := c.choosePolicy(r.Context(), tx, r.caller, a)
		if err != nil {
			return err
		}
		var id int64
		if err := tx.QueryRow(r.Context(), `INSERT INTO agreements (policy_id, active, draft) VALUES ($1, false, true) RETURNING id`, policy).Scan(&id); err != nil {
			return err
		}
		answer, err = c.reviseAgreement(r.Context(), tx, r.caller, id, actionCreate, *a)
		return err
	})
	return answer, err
}

func (c *consent) readAgreement(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	return c.agreementAt(r.Context(), c.DB(), id, 0)
}

// readPublishedAgreement is for showing to people, who do not see drafts.
func (c *consent) readPublishedAgreement(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	answer, err := c.agreementAt(r.Context(), c.DB(), id, 0)
	if err == nil && answer.DataAgreement.Lifecycle.Name == "Draft" {
		err = missing("data agreement")
	}
	return answer, err
}

func (c *consent) updateAgreement(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	a, err := r.agreement()
	if err != nil {
		return nil, err
	}
	a.ID = ""
	var answer agreementAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		row, err := lockAgreement(r.Context(), tx, id, "UPDATE")
		if err != nil {
			return err
		}
		if row.Terminated {
			return conflict("TERMINATED", "the agreement was terminated")
		}
		if answer, err = c.agreementAt(r.Context(), tx, id, row.Revision); err != nil {
			return err
		}
		if a.Policy == nil {
			a.Policy, a.PolicyRevision = answer.DataAgreement.Policy, answer.DataAgreement.PolicyRevision
		} else if _, err := c.choosePolicy(r.Context(), tx, r.caller, a); err != nil {
			return err
		}
		now := *answer.DataAgreement
		now.ID = ""
		if reflect.DeepEqual(now, *a) {
			return nil // nothing to keep, and nobody to tell
		}
		answer, err = c.reviseAgreement(r.Context(), tx, r.caller, id, actionUpdate, *a)
		return err
	})
	return answer, err
}

// terminateAgreement ends an agreement: nobody can agree to it any more, and
// the consents given to it no longer count. What was agreed to stays readable.
func (c *consent) terminateAgreement(r request) (any, error) {
	id, err := r.number()
	if err != nil {
		return nil, err
	}
	var answer agreementAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		row, err := lockAgreement(r.Context(), tx, id, "UPDATE")
		if err != nil {
			return err
		}
		if row.Terminated {
			return conflict("TERMINATED", "the agreement was terminated")
		}
		if answer, err = c.agreementAt(r.Context(), tx, id, row.Revision); err != nil {
			return err
		}
		answer.DataAgreement.Active = false
		answer, err = c.reviseAgreement(r.Context(), tx, r.caller, id, actionDelete, *answer.DataAgreement)
		return err
	})
	return map[string]any{"revision": answer.Revision}, err
}

// agreements are the latest revisions of those that condition, written in this
// program, lets through.
func (c *consent) agreements(r request, condition string) ([]*DataAgreement, error) {
	offset, limit, err := r.page()
	if err != nil {
		return nil, err
	}
	all, err := revisionsWhere(r.Context(), c.DB(), `v.id IN (SELECT revision_id FROM agreements WHERE `+condition+` ORDER BY id OFFSET $1 LIMIT $2)
		ORDER BY v.object_id::bigint`, offset, limit)
	if err != nil {
		return nil, err
	}
	agreements := make([]*DataAgreement, len(all))
	for i, v := range all {
		if agreements[i], err = v.agreement(); err != nil {
			return nil, err
		}
	}
	return agreements, nil
}

func (c *consent) listAgreements(r request) (any, error) {
	all, err := c.agreements(r, `terminated_at IS NULL`)
	return map[string]any{"dataAgreement": all}, err // the name in GovStack's document
}

func (c *consent) verifyAgreements(r request) (any, error) {
	all, err := c.agreements(r, `active`)
	return map[string]any{"dataAgreements": all}, err
}

func (c *consent) auditAgreements(r request) (any, error) {
	all, err := c.agreements(r, `true`)
	return map[string]any{"dataAgreements": all}, err
}

// notifyDue tells, a part at a time, who agreed to an agreement that changed,
// so that a system that knows how to reach them can. Who does not want to be
// told is left out.
func (c *consent) notifyDue(ctx context.Context) error {
	const part = 500
	for ctx.Err() == nil {
		done := false
		if err := pgx.BeginFunc(ctx, c.DB(), func(tx pgx.Tx) error {
			var revision, agreement int64
			var change, after string
			err := tx.QueryRow(ctx, `SELECT revision_id, agreement_id, change, after::text FROM notices ORDER BY revision_id LIMIT 1 FOR UPDATE SKIP LOCKED`).
				Scan(&revision, &agreement, &change, &after)
			if errors.Is(err, pgx.ErrNoRows) {
				done = true
				return nil
			}
			if err != nil {
				return err
			}
			rows, err := tx.Query(ctx, `SELECT r.individual_id::text FROM records r JOIN individuals i ON i.id = r.individual_id
				WHERE r.agreement_id = $1 AND r.individual_id > $2 AND r.opt_in AND i.notify AND `+isCurrent+`
				ORDER BY r.individual_id LIMIT $3`, agreement, after, part)
			if err != nil {
				return err
			}
			people, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			if len(people) > 0 {
				if err := c.Broadcast(ctx, tx, permRecord, eventNotify, map[string]any{"dataAgreementId": strconv.FormatInt(agreement, 10),
					"revisionId": strconv.FormatInt(revision, 10), "change": change, "individualIds": people}); err != nil {
					return err
				}
			}
			if len(people) < part {
				_, err = tx.Exec(ctx, `DELETE FROM notices WHERE revision_id = $1`, revision)
			} else {
				_, err = tx.Exec(ctx, `UPDATE notices SET after = $2 WHERE revision_id = $1`, revision, people[len(people)-1])
			}
			return err
		}); err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	return nil
}

// A webhook of GovStack's is a subscription of the SDK's to every event. The
// block makes the secret; one that is sent is not used.
func (c *consent) saveWebhook(r request) (any, error) {
	var body struct {
		Webhook *Webhook `json:"webhook"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Webhook == nil {
		return nil, invalid("the body has no webhook")
	}
	if t := body.Webhook.ContentType; t != "" && t != "application/json" {
		return nil, invalid("contentType must be application/json")
	}
	s := blocksdk.Subscription{URL: body.Webhook.PayloadURL, Events: options().Events, Disabled: body.Webhook.Disabled}
	if r.Method == http.MethodPut {
		id, err := r.identifier()
		if err != nil {
			return nil, err
		}
		s.ID = id
	}
	kept, secret, err := c.Subscribe(r.Context(), r.Client, s)
	return map[string]any{"webhook": webhook(kept, secret)}, webhookProblem(err)
}

func webhook(s blocksdk.Subscription, secret string) Webhook {
	return Webhook{ID: s.ID, PayloadURL: s.URL, ContentType: "application/json", Disabled: s.Disabled, SecretKey: secret}
}

func webhookProblem(err error) error {
	switch {
	case errors.Is(err, blocksdk.ErrInvalidWebhook):
		return invalid(err.Error())
	case errors.Is(err, blocksdk.ErrNoWebhook):
		return missing("webhook")
	}
	return err
}

func (c *consent) webhooks(r request) ([]Webhook, error) {
	all, err := c.Subscriptions(r.Context(), r.Client)
	webhooks := make([]Webhook, len(all))
	for i, s := range all {
		webhooks[i] = webhook(s, "")
	}
	return webhooks, err
}

func (c *consent) listWebhooks(r request) (any, error) {
	all, err := c.webhooks(r)
	return map[string]any{"webhooks": all}, err
}

func (c *consent) readWebhook(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	all, err := c.webhooks(r)
	if err != nil {
		return nil, err
	}
	for _, w := range all {
		if w.ID == id {
			return map[string]any{"webhook": w}, nil
		}
	}
	return nil, missing("webhook")
}

func (c *consent) deleteWebhook(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), webhookProblem(c.Unsubscribe(r.Context(), r.Client, id))
}
