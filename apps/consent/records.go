package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/jackc/pgx/v5"
)

const (
	stateUnsigned = "unsigned"
	stateSigned   = "signed"
)

// isCurrent is the one record among a person's for an agreement that counts:
// the one for the newest revision they answered to.
const isCurrent = `NOT EXISTS (SELECT 1 FROM records n WHERE n.individual_id = r.individual_id
	AND n.agreement_id = r.agreement_id AND n.agreement_revision_id > r.agreement_revision_id)`

// answer is what a person said, and what they sign.
type answer struct {
	DataAgreement             string `json:"dataAgreement"`
	DataAgreementRevision     string `json:"dataAgreementRevision"`
	DataAgreementRevisionHash string `json:"dataAgreementRevisionHash"`
	Individual                string `json:"individual"`
	OptIn                     bool   `json:"optIn"`
}

func (a answer) serialized() (string, error) {
	raw, err := json.Marshal(a)
	return string(raw), err
}

// recordData is the record as a revision keeps it. A signature is there by its
// hash: what it says of its signer is sealed.
type recordData struct {
	answer
	State         string `json:"state"`
	Signature     string `json:"signature,omitempty"`
	SignatureHash string `json:"signatureHash,omitempty"`
}

type recordRow struct {
	ID, Individual    string
	Agreement         int64
	AgreementRevision int64
	OptIn             bool
	State             string
	SignatureID       *int64
	Revision          *int64
}

const recordColumns = `r.id::text, r.individual_id::text, r.agreement_id, r.agreement_revision_id, r.opt_in, r.state, r.signature_id, r.revision_id`

// recordsWhere reads records whole. where is written in this program. Only
// those who are to see who signed get the signatures.
func (c *consent) recordsWhere(ctx context.Context, q querier, signatures bool, where string, args ...any) ([]ConsentRecord, error) {
	rows, err := q.Query(ctx, `SELECT `+recordColumns+` FROM records r WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[recordRow])
	if err != nil {
		return nil, err
	}
	var wantedRevisions, wantedSignatures []int64
	for _, r := range found {
		wantedRevisions = append(wantedRevisions, r.AgreementRevision)
		if r.SignatureID != nil && signatures {
			wantedSignatures = append(wantedSignatures, *r.SignatureID)
		}
	}
	revisions, err := revisionsWhere(ctx, q, `v.id = ANY ($1)`, wantedRevisions)
	if err != nil {
		return nil, err
	}
	revisionByID := map[string]*Revision{}
	agreementByID := map[string]*DataAgreement{}
	for _, v := range revisions {
		revisionByID[v.ID] = v
		if agreementByID[v.ID], err = v.agreement(); err != nil {
			return nil, err
		}
	}
	signatureByID := map[int64]*Signature{}
	if len(wantedSignatures) > 0 {
		rows, err := q.Query(ctx, `SELECT id, record_id::text, sealed FROM signatures WHERE id = ANY ($1)`, wantedSignatures)
		if err != nil {
			return nil, err
		}
		var id int64
		var record string
		var sealed []byte
		if _, err := pgx.ForEachRow(rows, []any{&id, &record, &sealed}, func() (err error) {
			signatureByID[id], err = c.openSignature(id, record, sealed)
			return err
		}); err != nil {
			return nil, err
		}
	}
	records := make([]ConsentRecord, len(found))
	for i, r := range found {
		revision := strconv.FormatInt(r.AgreementRevision, 10)
		records[i] = ConsentRecord{ID: r.ID, DataAgreement: agreementByID[revision], DataAgreementRevision: revisionByID[revision],
			DataAgreementRevisionHash: revisionByID[revision].SerializedHash, Individual: &Individual{ID: r.Individual}, OptIn: &r.OptIn, State: r.State}
		if r.SignatureID != nil {
			records[i].Signature = signatureByID[*r.SignatureID]
		}
	}
	return records, nil
}

type recordAnswer struct {
	ConsentRecord ConsentRecord `json:"consentRecord"`
	Revision      *Revision     `json:"revision"`
	Signature     *Signature    `json:"signature,omitempty"`
}

func (c *consent) recordByID(ctx context.Context, q querier, signatures bool, id string) (recordAnswer, error) {
	found, err := c.recordsWhere(ctx, q, signatures, `r.id = $1`, id)
	if err != nil {
		return recordAnswer{}, err
	}
	if len(found) == 0 {
		return recordAnswer{}, missing("consent record")
	}
	revisions, err := revisionsWhere(ctx, q, `v.id = (SELECT revision_id FROM records WHERE id = $1)`, id)
	if err != nil {
		return recordAnswer{}, err
	}
	if len(revisions) == 0 {
		return recordAnswer{}, missing("consent record")
	}
	return recordAnswer{ConsentRecord: found[0], Revision: revisions[0]}, nil
}

// openTo is the agreement's revision that people can agree to now. asked, if
// not 0, is the one the person was shown: when it is not that any more, they
// would agree to something they have not seen.
func openTo(ctx context.Context, tx pgx.Tx, agreement, asked int64) (int64, error) {
	row, err := lockAgreement(ctx, tx, agreement, "SHARE")
	switch {
	case err != nil:
		return 0, err
	case row.Draft && !row.Terminated:
		return 0, missing("data agreement")
	case !row.Active:
		return 0, conflict("NOT_ACTIVE", "the agreement is not open for consent")
	case asked != 0 && asked != row.Revision:
		return 0, conflict("AGREEMENT_CHANGED", "the agreement has changed since that revision; show the person the new one")
	}
	return row.Revision, nil
}

// answered is a person's answer to an agreement. Giving the same answer again
// changes nothing.
func (c *consent) answered(ctx context.Context, tx pgx.Tx, by caller, individual string, agreement, asked int64, optIn bool, signature *Signature) (string, error) {
	person, err := c.individualByID(ctx, tx, individual)
	if err != nil {
		return "", err
	}
	revision, err := openTo(ctx, tx, agreement, asked)
	if err != nil {
		return "", err
	}
	id := uuid.New()
	row := recordRow{}
	rows, err := tx.Query(ctx, `INSERT INTO records AS r (id, agreement_id, agreement_revision_id, individual_id, opt_in, forgettable)
		SELECT $1, $2, v.id, $4, $5, (v.snapshot::jsonb #>> '{objectData,forgettable}')::boolean FROM revisions v WHERE v.id = $3
		ON CONFLICT (agreement_revision_id, individual_id) DO UPDATE SET individual_id = EXCLUDED.individual_id
		RETURNING `+recordColumns, id, agreement, revision, individual, optIn)
	if err != nil {
		return "", err
	}
	if row, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[recordRow]); err != nil {
		return "", err
	}
	if signature == nil && row.Revision != nil && row.OptIn == optIn {
		return row.ID, nil
	}
	row.OptIn = optIn
	return row.ID, c.changeRecord(ctx, tx, by, row, person, signature)
}

func (c *consent) said(ctx context.Context, q querier, row recordRow) (answer, error) {
	var hash string
	err := q.QueryRow(ctx, `SELECT hash FROM revisions WHERE id = $1`, row.AgreementRevision).Scan(&hash)
	return answer{strconv.FormatInt(row.Agreement, 10), strconv.FormatInt(row.AgreementRevision, 10), hash, row.Individual, row.OptIn}, err
}

// changeRecord keeps the row, which the transaction has locked, with its
// revision, audit entry and event. A signature is of this very answer: without
// a new one the record is not signed any more.
func (c *consent) changeRecord(ctx context.Context, tx pgx.Tx, by caller, row recordRow, person Individual, signature *Signature) error {
	said, err := c.said(ctx, tx, row)
	if err != nil {
		return err
	}
	data := recordData{answer: said, State: stateUnsigned}
	row.SignatureID = nil
	if signature != nil {
		what, err := said.serialized()
		if err != nil {
			return err
		}
		if err := c.checkSignature(*signature, what, person, time.Now()); err != nil {
			return err
		}
		id, err := c.keepSignature(ctx, tx, row.ID, signature)
		if err != nil {
			return err
		}
		if signature.SignedWithoutObjectReference {
			if err := isNew(ctx, tx, row, *signature); err != nil {
				return err
			}
		}
		row.SignatureID = &id
		data.State, data.Signature, data.SignatureHash = stateSigned, signature.ID, digest(signature.Payload+"\n"+signature.Signature)
	}
	notify, err := c.notifies(ctx, tx, row.Individual)
	if err != nil {
		return err
	}
	action := actionUpdate
	if row.Revision == nil {
		action = actionCreate
	}
	revision, err := c.revise(ctx, tx, by, row.Individual, schemaRecord, row.ID, action, data)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE records SET opt_in = $2, state = $3, signature_id = $4, revision_id = $5 WHERE id = $1`,
		row.ID, row.OptIn, data.State, row.SignatureID, revision); err != nil {
		return err
	}
	if err := blocksdk.Audit(ctx, tx, by.entry("consent-record."+action, "consent-record:"+row.ID,
		map[string]any{"revision": revision, "opt_in": row.OptIn, "state": data.State})); err != nil {
		return err
	}
	return c.Broadcast(ctx, tx, permVerify, eventRecord, recordEvent{row.ID, said.DataAgreement, row.Individual, row.OptIn, data.State, notify})
}

// isNew refuses a signature that refers to no record and is from before what the
// person said last, or before they were forgotten: they may have said no since.
func isNew(ctx context.Context, tx pgx.Tx, row recordRow, s Signature) error {
	at, err := time.Parse(time.RFC3339Nano, s.Timestamp)
	if err != nil {
		return err
	}
	var old bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE($3 < GREATEST((SELECT at FROM revisions WHERE id = $2), (SELECT forgotten_at FROM individuals WHERE id = $1)), false)`,
		row.Individual, row.Revision, at).Scan(&old); err != nil {
		return err
	}
	if old {
		return conflict("RECORD_CHANGED", "the record has changed since the signature was made; make a new one")
	}
	return nil
}

type recordEvent struct {
	ConsentRecordID  string `json:"consentRecordId"`
	DataAgreementID  string `json:"dataAgreementId"`
	IndividualID     string `json:"individualId"`
	OptIn            bool   `json:"optIn"`
	State            string `json:"state"`
	NotifyIndividual bool   `json:"notifyIndividual"`
}

func (r request) optIn() (bool, error) {
	switch r.query("optIn") {
	case "", "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, invalid("optIn must be true or false")
}

func (c *consent) agreeTo(r request) (any, error) {
	agreement, err := r.number()
	if err != nil {
		return nil, err
	}
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	asked, err := optionalNumber(r.query("revisionId"), "revisionId")
	if err != nil {
		return nil, err
	}
	optIn, err := r.optIn()
	if err != nil {
		return nil, err
	}
	var result recordAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		id, err := c.answered(r.Context(), tx, r.caller, individual, agreement, asked, optIn, nil)
		if err != nil {
			return err
		}
		result, err = c.recordByID(r.Context(), tx, true, id)
		return err
	})
	return result, err
}

// draftRecord is a record and a signature that are not kept yet: what a person
// is shown, and what they sign.
func (c *consent) draftRecord(r request) (any, error) {
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	agreement, err := number(r.query("dataAgreementId"), "dataAgreementId")
	if err != nil {
		return nil, err
	}
	asked, err := optionalNumber(r.query("revisionId"), "revisionId")
	if err != nil {
		return nil, err
	}
	optIn, err := r.optIn()
	if err != nil {
		return nil, err
	}
	var result recordAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		person, err := c.individualByID(r.Context(), tx, individual)
		if err != nil {
			return err
		}
		revision, err := openTo(r.Context(), tx, agreement, asked)
		if err != nil {
			return err
		}
		shown, err := c.agreementAt(r.Context(), tx, agreement, revision)
		if err != nil {
			return err
		}
		what, err := answer{shown.DataAgreement.ID, shown.Revision.ID, shown.Revision.SerializedHash, individual, optIn}.serialized()
		if err != nil {
			return err
		}
		signature, err := unsigned(signedPart{}, what, "", person)
		if err != nil {
			return err
		}
		result = recordAnswer{Signature: &signature, ConsentRecord: ConsentRecord{DataAgreement: shown.DataAgreement, DataAgreementRevision: shown.Revision,
			DataAgreementRevisionHash: shown.Revision.SerializedHash, Individual: &Individual{ID: individual}, OptIn: &optIn, State: stateUnsigned}}
		return nil
	})
	return map[string]any{"consentRecord": result.ConsentRecord, "signature": result.Signature}, err
}

// createSigned keeps what draftRecord made, once it is signed.
func (c *consent) createSigned(r request) (any, error) {
	var body struct {
		ConsentRecord *ConsentRecord `json:"consentRecord"`
		Signature     *Signature     `json:"signature"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	record := body.ConsentRecord
	if record == nil || body.Signature == nil || record.DataAgreement == nil || record.DataAgreementRevision == nil || record.Individual == nil || record.OptIn == nil {
		return nil, invalid("the body needs a signature, and a consentRecord with its dataAgreement, dataAgreementRevision, individual and optIn")
	}
	agreement, err := number(record.DataAgreement.ID, "the agreement's id")
	if err != nil {
		return nil, err
	}
	asked, err := number(record.DataAgreementRevision.ID, "the revision's id")
	if err != nil {
		return nil, err
	}
	individual, err := identifier(record.Individual.ID, "the individual's id")
	if err != nil {
		return nil, err
	}
	if named := r.Header.Get(headerIndividual); named != "" && named != individual {
		return nil, invalid("the header and the record name different individuals")
	}
	if !body.Signature.SignedWithoutObjectReference || body.Signature.ObjectReference != "" {
		return nil, invalid("the signature refers to a record that is already kept")
	}
	body.Signature.ID = "" // the block gives it
	var result recordAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		id, err := c.answered(r.Context(), tx, r.caller, individual, agreement, asked, *record.OptIn, body.Signature)
		if err != nil {
			return err
		}
		result, err = c.recordByID(r.Context(), tx, true, id)
		result.Signature = result.ConsentRecord.Signature
		return err
	})
	return result, err
}

func (c *consent) recordList(r request, signatures bool, where string, args ...any) (any, error) {
	offset, limit, err := r.page()
	if err != nil {
		return nil, err
	}
	n := strconv.Itoa(len(args) + 1)
	m := strconv.Itoa(len(args) + 2)
	all, err := c.recordsWhere(r.Context(), c.DB(), signatures, where+` ORDER BY r.created_at, r.id OFFSET $`+n+` LIMIT $`+m, append(args, offset, limit)...)
	return map[string]any{"consentRecords": all}, err
}

func (c *consent) currentRecords(r request) (any, error) {
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	return c.recordList(r, true, `r.individual_id = $1 AND `+isCurrent, individual)
}

func (c *consent) agreementRecords(r request) (any, error) {
	agreement, err := r.number()
	if err != nil {
		return nil, err
	}
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	return c.recordList(r, true, `r.individual_id = $1 AND r.agreement_id = $2`, individual, agreement)
}

func (c *consent) currentRecord(r request) (any, error) {
	agreement, err := r.number()
	if err != nil {
		return nil, err
	}
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	found, err := c.recordsWhere(r.Context(), c.DB(), true, `r.individual_id = $1 AND r.agreement_id = $2 AND `+isCurrent, individual, agreement)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, missing("consent record")
	}
	return map[string]any{"consentRecord": found[0]}, nil
}

// lockRecord keeps one of the person's records, and its agreement, as they are
// until the transaction ends. It must be the one that counts.
func (c *consent) lockRecord(ctx context.Context, tx pgx.Tx, id, individual string) (row recordRow, agreement agreementRow, person Individual, err error) {
	err = tx.QueryRow(ctx, `SELECT agreement_id FROM records WHERE id = $1 AND individual_id = $2`, id, individual).Scan(&row.Agreement)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, agreement, person, missing("consent record")
	}
	if err != nil {
		return row, agreement, person, err
	}
	// In the order that answered locks them.
	if agreement, err = lockAgreement(ctx, tx, row.Agreement, "SHARE"); err != nil {
		return row, agreement, person, err
	}
	rows, err := tx.Query(ctx, `SELECT `+recordColumns+` FROM records r WHERE r.id = $1 FOR UPDATE`, id)
	if err != nil {
		return row, agreement, person, err
	}
	if row, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[recordRow]); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = missing("consent record")
		}
		return row, agreement, person, err
	}
	var current bool
	if err := tx.QueryRow(ctx, `SELECT `+isCurrent+` FROM records r WHERE r.id = $1`, id).Scan(&current); err != nil {
		return row, agreement, person, err
	}
	if !current {
		return row, agreement, person, conflict("SUPERSEDED", "the individual has answered to a newer revision of the agreement")
	}
	person, err = c.individualByID(ctx, tx, individual)
	return row, agreement, person, err
}

// updateRecord takes a consent back, or gives it again. Taking it back is
// always possible; giving it needs the agreement as it is now.
func (c *consent) updateRecord(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	var body struct {
		ConsentRecord *ConsentRecord `json:"consentRecord"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.ConsentRecord == nil || body.ConsentRecord.OptIn == nil {
		return nil, invalid("the body needs a consentRecord with optIn, which is all that can be changed")
	}
	optIn := *body.ConsentRecord.OptIn
	var result recordAnswer
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		row, agreement, person, err := c.lockRecord(r.Context(), tx, id, individual)
		if err != nil {
			return err
		}
		if row.OptIn != optIn {
			if optIn && !agreement.Active {
				return conflict("NOT_ACTIVE", "the agreement is not open for consent")
			}
			if optIn && agreement.Revision != row.AgreementRevision {
				return conflict("AGREEMENT_CHANGED", "the agreement has changed since; show the person the new one")
			}
			row.OptIn = optIn
			if err := c.changeRecord(r.Context(), tx, r.caller, row, person, nil); err != nil {
				return err
			}
		}
		result, err = c.recordByID(r.Context(), tx, true, id)
		return err
	})
	return result, err
}

func (r request) signature() (*Signature, error) {
	var body struct {
		Signature *Signature `json:"signature"`
	}
	if err := r.read(&body); err != nil {
		return nil, err
	}
	if body.Signature == nil {
		return nil, invalid("the body has no signature")
	}
	return body.Signature, nil
}

// prepareSignature makes the signature for a record that is already kept,
// ready to be signed. The caller chooses who signs and how.
func (c *consent) prepareSignature(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	asked, err := r.signature()
	if err != nil {
		return nil, err
	}
	var made Signature
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		row, _, person, err := c.lockRecord(r.Context(), tx, id, individual)
		if err != nil {
			return err
		}
		said, err := c.said(r.Context(), tx, row)
		if err != nil {
			return err
		}
		what, err := said.serialized()
		if err != nil {
			return err
		}
		if made, err = unsigned(asked.signedPart, what, strconv.FormatInt(*row.Revision, 10), person); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM signatures WHERE record_id = $1 AND NOT signed`, id); err != nil {
			return err
		}
		_, err = c.keepSignature(r.Context(), tx, id, &made)
		return err
	})
	return map[string]any{"signature": made}, err
}

// addSignature completes the signature that prepareSignature made.
func (c *consent) addSignature(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	given, err := r.signature()
	if err != nil {
		return nil, err
	}
	var signature *Signature
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		row, _, person, err := c.lockRecord(r.Context(), tx, id, individual)
		if err != nil {
			return err
		}
		var signatureID int64
		var sealed []byte
		err = tx.QueryRow(r.Context(), `SELECT id, sealed FROM signatures WHERE record_id = $1 AND NOT signed`, id).Scan(&signatureID, &sealed)
		if errors.Is(err, pgx.ErrNoRows) {
			return conflict("NOT_PREPARED", "there is no signature of the record waiting to be signed; make one first")
		}
		if err != nil {
			return err
		}
		if signature, err = c.openSignature(signatureID, id, sealed); err != nil {
			return err
		}
		if given.Payload != "" && given.Payload != signature.Payload {
			return invalid("the payload is not the one that was made for signing")
		}
		if signature.ObjectReference != strconv.FormatInt(*row.Revision, 10) {
			return conflict("RECORD_CHANGED", "the record has changed since the signature was made; make a new one")
		}
		signature.Signature, signature.VerificationJWSHeader = given.Signature, given.VerificationJWSHeader
		return c.changeRecord(r.Context(), tx, r.caller, row, person, signature)
	})
	return map[string]any{"signature": signature}, err
}

// forget deletes the person's records of agreements that allow it, and what
// their revisions say. The hashes stay, so that the chain can still be checked.
// An older consent that cannot be forgotten, and would be the newest answer
// now, is taken back: whoever asks to be forgotten does not agree again.
func (c *consent) forget(r request) (any, error) {
	individual, err := r.individual()
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(r.Context(), c.DB(), func(tx pgx.Tx) error {
		notify, err := c.notifies(r.Context(), tx, individual)
		if err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT `+recordColumns+` FROM records r WHERE r.individual_id = $1 AND r.forgettable ORDER BY r.id FOR UPDATE`, individual)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[recordRow])
		if err != nil || len(found) == 0 {
			return err
		}
		ids := make([]string, len(found))
		for i, row := range found {
			ids[i] = row.ID
		}
		person, err := c.individualByID(r.Context(), tx, individual)
		if err != nil {
			return err
		}
		rows, err = tx.Query(r.Context(), `SELECT `+recordColumns+` FROM records r WHERE r.individual_id = $1 AND r.opt_in AND NOT r.forgettable AND NOT `+isCurrent+`
			AND NOT EXISTS (SELECT 1 FROM records n WHERE n.individual_id = r.individual_id AND n.agreement_id = r.agreement_id
				AND n.agreement_revision_id > r.agreement_revision_id AND NOT n.forgettable) ORDER BY r.id FOR UPDATE`, individual)
		if err != nil {
			return err
		}
		older, err := pgx.CollectRows(rows, pgx.RowToStructByPos[recordRow])
		if err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `INSERT INTO forgotten_payloads SELECT payload_hash FROM signatures WHERE signed AND record_id = ANY ($1::uuid[]) ON CONFLICT DO NOTHING`, ids); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `UPDATE individuals SET forgotten_at = $2 WHERE id = $1`, individual, time.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `DELETE FROM records WHERE id = ANY ($1::uuid[])`, ids); err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `UPDATE revisions SET snapshot = NULL, by_individual = NULL WHERE schema_name = $1 AND object_id = ANY ($2)`, schemaRecord, ids); err != nil {
			return err
		}
		for _, row := range found {
			if err := blocksdk.Audit(r.Context(), tx, r.entry("consent-record.forget", "consent-record:"+row.ID, nil)); err != nil {
				return err
			}
			if row.OptIn {
				if err := c.Broadcast(r.Context(), tx, permVerify, eventRecord, recordEvent{row.ID, strconv.FormatInt(row.Agreement, 10), individual, false, stateUnsigned, notify}); err != nil {
					return err
				}
			}
		}
		for _, row := range older {
			row.OptIn = false
			if err := c.changeRecord(r.Context(), tx, r.caller, row, person, nil); err != nil {
				return err
			}
		}
		return nil
	})
	return json.RawMessage(`{}`), err
}

// filter adds to a condition what the query asks for of the records.
func (r request) filter(where string) (string, []any, error) {
	var args []any
	if raw := r.query("dataAgreementId"); raw != "" {
		agreement, err := number(raw, "dataAgreementId")
		if err != nil {
			return "", nil, err
		}
		args = append(args, agreement)
		where += ` AND r.agreement_id = $` + strconv.Itoa(len(args))
	}
	if r.query("individualId") != "" || r.Header.Get(headerIndividual) != "" {
		individual, err := r.individual()
		if err != nil {
			return "", nil, err
		}
		args = append(args, individual)
		where += ` AND r.individual_id = $` + strconv.Itoa(len(args))
	}
	return where, args, nil
}

// isInForce is a yes, the person's newest answer, to an agreement that is still
// active.
const isInForce = `r.opt_in AND EXISTS (SELECT 1 FROM agreements a WHERE a.id = r.agreement_id AND a.active) AND ` + isCurrent

// verifyRecords are the consents in force, and nothing else.
func (c *consent) verifyRecords(r request) (any, error) {
	where, args, err := r.filter(isInForce)
	if err != nil {
		return nil, err
	}
	return c.recordList(r, false, where, args...)
}

func (c *consent) verifyRecord(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	var answer struct {
		recordAnswer
		InForce bool `json:"inForce"` // ours: a yes that no longer counts is still a yes
	}
	if answer.recordAnswer, err = c.recordByID(r.Context(), c.DB(), false, id); err != nil {
		return nil, err
	}
	err = c.DB().QueryRow(r.Context(), `SELECT EXISTS (SELECT FROM records r WHERE r.id = $1 AND `+isInForce+`)`, id).Scan(&answer.InForce)
	return answer, err
}

func (c *consent) auditRecords(r request) (any, error) {
	where, args, err := r.filter(`true`)
	if err != nil {
		return nil, err
	}
	return c.recordList(r, true, where, args...)
}

func (c *consent) auditRecord(r request) (any, error) {
	id, err := r.identifier()
	if err != nil {
		return nil, err
	}
	return c.recordByID(r.Context(), c.DB(), true, id)
}
