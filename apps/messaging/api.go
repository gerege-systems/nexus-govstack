package main

import (
	"errors"
	"net/http"

	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
)

func (m *messaging) create(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var o order
	if !blocksdk.Read(w, r, &o) {
		return
	}
	if o.TransactionID == "" {
		blocksdk.Fail(w, http.StatusBadRequest, "INVALID_MESSAGE", "transaction_id is needed: your own id for this message, so that sending it twice is safe")
		return
	}
	id, created, err := m.accept(r.Context(), c, o)
	if !accepted(w, r, err, http.StatusBadRequest) {
		return
	}
	code := http.StatusAccepted
	if !created {
		code = http.StatusOK
	}
	blocksdk.Answer(w, code, map[string]string{"id": id, "message": "Message received"})
}

// accepted answers for an error of accept, and reports whether there was none.
// invalid is the status of a request that is wrong in itself.
func accepted(w http.ResponseWriter, r *http.Request, err error, invalid int) bool {
	var wrong errInvalid
	switch {
	case err == nil:
		return true
	case errors.As(err, &wrong):
		blocksdk.Fail(w, invalid, "INVALID_MESSAGE", wrong.Error())
	case errors.Is(err, errChannelOff):
		blocksdk.Fail(w, http.StatusServiceUnavailable, "CHANNEL_OFF", "this block is not set up to send on that channel")
	case errors.Is(err, errTaken):
		blocksdk.Fail(w, http.StatusConflict, "DUPLICATE", "transaction_id was used for a different message")
	default:
		blocksdk.Broken(w, r, err)
	}
	return false
}

func (m *messaging) show(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	s, found, err := m.status(r.Context(), c, chi.URLParam(r, "id"))
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
	case !found:
		blocksdk.Fail(w, http.StatusNotFound, "NOT_FOUND", "no such message")
	default:
		blocksdk.Answer(w, http.StatusOK, s)
	}
}

func (m *messaging) cancel(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	n, err := m.stop(r.Context(), c, chi.URLParam(r, "id"))
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
	case n == 0:
		blocksdk.Fail(w, http.StatusConflict, "NOTHING_SCHEDULED", "nothing of this message is still to be sent")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (m *messaging) resend(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	n, err := m.again(r.Context(), c, chi.URLParam(r, "id"))
	switch {
	case err != nil:
		blocksdk.Broken(w, r, err)
	case n == 0:
		blocksdk.Fail(w, http.StatusConflict, "NOTHING_TO_RESEND", "there is no unsent message, or its text is no longer kept")
	default:
		blocksdk.Answer(w, http.StatusAccepted, map[string]int64{"resent": n})
	}
}
