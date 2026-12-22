/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package rp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (c *client) Representations(ctx context.Context, userEtsi string) ([]Representation, error) {
	userEtsi = strings.TrimSpace(userEtsi)
	if userEtsi == "" {
		return nil, errors.New("eid: empty person identifier")
	}
	raw, status, err := c.get(ctx, "/organization/representations/etsi/"+url.PathEscape(userEtsi))
	if err != nil {
		return nil, err
	}
	// Not found is an answer, not a failure: this citizen represents nobody.
	if status == http.StatusNotFound {
		return []Representation{}, nil
	}
	if status >= 300 {
		return nil, fmt.Errorf("eid representations: status %d: %s", status, snippet(raw))
	}
	var out struct {
		Representations []struct {
			OrgEtsi     string     `json:"orgEtsi"`
			OrgRegister string     `json:"orgRegister"`
			OrgName     string     `json:"orgName"`
			OrgNameEn   string     `json:"orgNameEn"`
			Role        string     `json:"role"`
			RoleLabel   string     `json:"roleLabel"`
			RightType   string     `json:"rightType"`
			Source      string     `json:"source"`
			ValidFrom   *time.Time `json:"validFrom"`
			ValidTo     *time.Time `json:"validTo"`
		} `json:"representations"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("eid representations: invalid answer: %s", snippet(raw))
	}
	reps := make([]Representation, 0, len(out.Representations))
	for _, r := range out.Representations {
		reps = append(reps, Representation(r))
	}
	return reps, nil
}

// userPKIPaths is the CA's route for each resource, before the identifier.
var userPKIPaths = map[string]string{
	"summary":         "/person/summary/etsi/",
	"certificates":    "/certificates/etsi/",
	"devices":         "/devices/etsi/",
	"activity":        "/rp/activity/etsi/",
	"children":        "/person/children/etsi/",
	"representations": "/organization/representations/etsi/",
}

// ErrUnknownUserResource is a resource UserPKI does not ask the CA for.
var ErrUnknownUserResource = errors.New("eid: unknown person resource")

func (c *client) UserPKI(ctx context.Context, resource, userEtsi, rawQuery string) (json.RawMessage, int, error) {
	prefix, ok := userPKIPaths[resource]
	if !ok {
		return nil, 0, fmt.Errorf("%w %q", ErrUnknownUserResource, resource)
	}
	if userEtsi = strings.TrimSpace(userEtsi); userEtsi == "" {
		return nil, 0, errors.New("eid: empty person identifier")
	}
	path := prefix + url.PathEscape(userEtsi)
	if rawQuery != "" {
		path += "?" + rawQuery
	}
	raw, status, err := c.get(ctx, path)
	if err != nil {
		return nil, status, err
	}
	if !json.Valid(raw) {
		return nil, status, fmt.Errorf("eid %s: invalid answer: %s", resource, snippet(raw))
	}
	return json.RawMessage(raw), status, nil
}
