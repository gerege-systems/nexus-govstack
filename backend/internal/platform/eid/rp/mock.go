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
	"time"
)

// Mock is the relying-party client of the mock rail (EID_MOCK_MODE): every
// read answers for one canned citizen and nothing reaches the CA.
//
// It implements Client method by method and embeds nothing. The mock this
// replaced embedded the real client and overrode two reads, so every method it
// did not override — and every service that built its own client instead of
// asking for that one — went to the real CA without a relying-party secret and
// answered 502 locally. A method added to Client now fails to compile here
// until the mock rail answers it too.
type Mock struct{}

var _ Client = Mock{}

// ErrMockSession is a sign-in session asked of the mock client. The mock rail
// runs its sessions in the service (identity/eid startMock, eidmongolia's
// mockStart), which never hands them to a client.
var ErrMockSession = errors.New("eid mock rail: sessions are answered by the service, not the client")

// MockRepresentations are the organisations the mock citizen may act for: three
// demo companies, so a person with more than one can be tried locally.
var MockRepresentations = []Representation{{
	OrgEtsi: "NTRMN-1234567", OrgRegister: "1234567", OrgName: "Демо ХХК",
	Role: "ceo", RoleLabel: "Гүйцэтгэх захирал", RightType: "ADMIN", Source: "REGISTRY", ValidFrom: ptr(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
}, {
	OrgEtsi: "NTRMN-7654321", OrgRegister: "7654321", OrgName: "Туршилт ХХК",
	Role: "ceo", RoleLabel: "Гүйцэтгэх захирал", RightType: "ADMIN", Source: "REGISTRY", ValidFrom: ptr(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
}, {
	OrgEtsi: "NTRMN-5550123", OrgRegister: "5550123", OrgName: "Сорил ХХК",
	Role: "ceo", RoleLabel: "Гүйцэтгэх захирал", RightType: "ADMIN", Source: "REGISTRY", ValidFrom: ptr(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
}}

var mockUserRecords = map[string]string{
	"summary": `{"personEtsi":"mock-etsi","firstName":"Баталгаажсан","lastName":"Иргэн",
		"certificates":{"valid":1,"revoked":0,"expired":0,"suspended":0,"total":1},
		"activity":{"authentication":1,"signature":0},"devicesActive":1,"devicesTotal":1,"representationCount":3}`,
	"certificates": `{"certificates":[{"documentNumber":"MOCK0001","type":"AUTHENTICATION","serialNumber":"01",
		"certificateLevel":"QUALIFIED","status":"VALID","notBefore":"2026-01-01T00:00:00Z","notAfter":"2031-01-01T00:00:00Z",
		"issuerDn":"CN=Mock e-ID CA"}]}`,
	"devices": `{"devices":[{"deviceId":"mock-device","documentNumber":"MOCK0001","platform":"ios",
		"enrolledAt":"2026-01-01T00:00:00Z","active":true}]}`,
	"activity": `{"counts":{"authentication":1,"signature":0},"sessions":[{"flow":"authentication","outcome":"OK",
		"rpName":"Gerege Nexus (mock)","timestamp":"2026-01-01T00:00:00Z"}],"total":1,"limit":20,"offset":0}`,
	"children": `{"children":[]}`,
	"representations": `{"representations":[{"orgEtsi":"NTRMN-1234567","orgRegister":"1234567","orgName":"Демо ХХК",
		"role":"ceo","roleLabel":"Гүйцэтгэх захирал","rightType":"ADMIN","source":"REGISTRY","validFrom":"2026-01-01T00:00:00Z"},
		{"orgEtsi":"NTRMN-7654321","orgRegister":"7654321","orgName":"Туршилт ХХК",
		"role":"ceo","roleLabel":"Гүйцэтгэх захирал","rightType":"ADMIN","source":"REGISTRY","validFrom":"2026-01-01T00:00:00Z"},
		{"orgEtsi":"NTRMN-5550123","orgRegister":"5550123","orgName":"Сорил ХХК",
		"role":"ceo","roleLabel":"Гүйцэтгэх захирал","rightType":"ADMIN","source":"REGISTRY","validFrom":"2026-01-01T00:00:00Z"}]}`,
}

func (Mock) QRInitiate(context.Context, string, string, string) (*StartResult, error) {
	return nil, ErrMockSession
}

func (Mock) Initiate(context.Context, string, string, string) (*StartResult, error) {
	return nil, ErrMockSession
}

func (Mock) Session(context.Context, string, int) (*SessionResult, error) {
	return nil, ErrMockSession
}

func (Mock) QRLink(context.Context, string) (string, error) { return "", ErrNoDeviceLink }

func (Mock) Representations(context.Context, string) ([]Representation, error) {
	return MockRepresentations, nil
}

func (Mock) UserPKI(_ context.Context, resource, _, _ string) (json.RawMessage, int, error) {
	body, ok := mockUserRecords[resource]
	if !ok {
		return nil, 0, fmt.Errorf("%w %q", ErrUnknownUserResource, resource)
	}
	return json.RawMessage(body), 200, nil
}

func ptr[T any](v T) *T { return &v }
