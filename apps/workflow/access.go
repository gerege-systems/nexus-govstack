package main

import (
	"errors"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk/blockapi"
)

const (
	headerMediator = blockapi.HeaderMediator
	// headerPerson is the person at the calling system, by the user name that
	// they were provisioned with.
	headerPerson = "X-WorkflowBB-User"
)

type (
	request = blockapi.Request
	handler = blockapi.Handler
	problem = blockapi.Problem
	person  = blockapi.Person
	execer  = blockapi.Execer
	querier = blockapi.Querier
)

var (
	invalid   = blockapi.Invalid
	conflict  = blockapi.Conflict
	forbidden = blockapi.Forbidden
	missing   = blockapi.Missing
	created   = blockapi.Created
	accepted  = blockapi.Accepted
	gone      = blockapi.Gone
	badBody   = blockapi.BadBody
	encode    = blockapi.Encode
)

// explain answers what a process, and not the block, did wrong.
func explain(err error) error {
	var t thrown
	if errors.As(err, &t) {
		return problem{Status: http.StatusBadRequest, Code: "PROCESS", Message: t.Error()}
	}
	if errors.Is(err, errGone) {
		return conflict("OVER", "it is over already")
	}
	return err
}
