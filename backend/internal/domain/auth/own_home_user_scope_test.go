/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// refusingGrants fails the test's expectation loudly if the permission store is
// asked: a session in no workspace has no workspace to ask about.
type refusingGrants struct{ asked *bool }

func (g refusingGrants) GetUserPermissions(context.Context, string, string) (map[string]bool, error) {
	*g.asked = true
	return nil, errors.New("asked for the permissions of no workspace")
}

// A session acting in no workspace (person scope) reaching one of the own-home
// gates is refused with 403 and the gate's usual words. It used to be handed to
// a query with an empty workspace id, which the database rejects, and answered
// 500. Neither gate has a database here: reaching for one is the failure.
func TestTheOwnHomeGatesRefuseASessionInNoWorkspace(t *testing.T) {
	asked := false
	h := &Handlers{permissions: refusingGrants{asked: &asked}}
	reached := false
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusNoContent)
	})

	for _, gate := range []struct {
		name    string
		handler http.Handler
		words   string
	}{
		{"RequirePermissionOrOwnHome", h.RequirePermissionOrOwnHome("sso_clients.manage")(next), "forbidden: sso_clients.manage required"},
		{"RequireAdminOrOwnHome", h.RequireAdminOrOwnHome(next), "forbidden: workspace administrator role required"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req = req.WithContext(WithUserContext(req.Context(), UserClaims{UserID: "8b4c3f0e-0000-4000-8000-000000000001"}))
		rec := httptest.NewRecorder()
		gate.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s answered %d to a session in no workspace, want 403 (body %q)", gate.name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), gate.words) {
			t.Errorf("%s refused with %q, want the gate's usual %q", gate.name, rec.Body.String(), gate.words)
		}
	}
	if reached {
		t.Error("a session in no workspace was let through an own-home gate")
	}
	if asked {
		t.Error("the permission store was asked about no workspace")
	}

	// Nobody signed in at all is still 401, before either check.
	rec := httptest.NewRecorder()
	h.RequireAdminOrOwnHome(next).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous got %d, want 401", rec.Code)
	}
}
