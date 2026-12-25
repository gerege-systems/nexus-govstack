package main

import (
	"context"
	"errors"
	"time"

	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk"
	"github.com/govstack-mn/nexus-govstack/backend/pkg/blocksdk/blockapi"
	"github.com/jackc/pgx/v5"
)

// headerPerson is the person at the calling system: of a portal the applicant,
// of a back office the operator, by the user name they were provisioned with.
const headerPerson = "X-RegistrationBB-User"

type (
	request = blockapi.Request
	handler = blockapi.Handler
	problem = blockapi.Problem
	person  = blockapi.Person
	who     = blockapi.Who
	execer  = blockapi.Execer
	querier = blockapi.Querier
)

var (
	invalid   = blockapi.Invalid
	conflict  = blockapi.Conflict
	forbidden = blockapi.Forbidden
	missing   = blockapi.Missing
	created   = blockapi.Created
	gone      = blockapi.Gone
	encode    = blockapi.Encode
)

// itself is the block, when nobody asked.
var itself = who{Actor: "block"}

type registration struct {
	blockapi.API
	models models
	scans  chan struct{} // the pictures that are being read
	paces  paces
}

// note writes a line of the log. detail has ids and states, and nobody's data.
func (g *registration) note(ctx context.Context, db execer, by who, application *string, service, action string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	_, err := db.Exec(ctx, `INSERT INTO log (application_id, service, action, actor, person, affiliation, detail) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		application, service, action, by.Actor, by.Person, by.Affiliation, detail)
	return err
}

// today is the day it is where the block is run.
func today() time.Time {
	y, m, d := time.Now().In(zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

var zone = time.UTC

// explain answers what a call to another system did wrong.
func explain(err error) error {
	var failed blockapi.CallError
	if errors.As(err, &failed) {
		return problem{Status: 502, Code: failed.Code, Message: failed.Message}
	}
	return err
}

func none(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func audit(ctx context.Context, tx pgx.Tx, by who, action, target string) error {
	return blocksdk.Audit(ctx, tx, blocksdk.Entry{Actor: by.Actor, Action: action, Target: target})
}
