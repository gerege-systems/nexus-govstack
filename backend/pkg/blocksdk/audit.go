/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package blocksdk

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Entry is a line of the audit log: who did what to which thing. Detail is for
// identifiers and states. It never carries a message's text, a person's data or
// a secret: the log cannot be edited afterwards.
type Entry struct {
	ID     int64          `json:"id"`
	At     time.Time      `json:"at"`
	Actor  string         `json:"actor"`
	Action string         `json:"action"`
	Target string         `json:"target"`
	Detail map[string]any `json:"detail"`
}

// Audit writes e in tx, so that the change and its record are kept or lost
// together. The database refuses to change or delete what was written.
func Audit(ctx context.Context, tx pgx.Tx, e Entry) error {
	if e.Detail == nil {
		e.Detail = map[string]any{}
	}
	detail, err := json.Marshal(e.Detail)
	if err != nil {
		return fmt.Errorf("blocksdk: audit detail: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO block_audit (actor, action, target, detail) VALUES ($1, $2, $3, $4)`,
		e.Actor, e.Action, e.Target, detail); err != nil {
		return fmt.Errorf("blocksdk: audit: %w", err)
	}
	return nil
}

// auditPage is the entries before one, newest first; before 0 is the newest.
func (b *Block) auditPage(ctx context.Context, before int64, limit int) ([]Entry, error) {
	rows, err := b.db.Query(ctx, `SELECT id, at, actor, action, target, detail FROM block_audit
		WHERE $1 = 0 OR id < $1 ORDER BY id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
}
