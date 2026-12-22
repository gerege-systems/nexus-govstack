/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// The shell's types are written by hand, and so were the keys here. /me sent
// its notices under "Notices" and a Maintenance window as kind "Maintenance";
// the shell read "notices" and "maintenance", so the banner for a platform in
// Maintenance was never drawn, and the 503 a write got was shown as a server
// fault. Each side's tests passed, because each side tested its own spelling.
//
// testdata/me.json and testdata/maintenance_refusal.json are now the one
// spelling: what this package sends has to be those files (below, and against
// the real handlers in me_contract_db_test.go), and the frontend draws the
// shell from the same two files (frontends/modern/tests/me-contract.test.tsx,
// frontends/modern/tests/describe-error.test.ts). Changing a name means changing the
// file, and the other side's test says what it broke.

// wireFixture is testdata/<name> as a JSON client reads it.
func wireFixture(t *testing.T, name string) any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read the fixture: %v", err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("testdata/%s is not JSON: %v", name, err)
	}
	return tree
}

// onTheWire is value as a JSON client reads it.
func onTheWire(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("read back what was marshalled: %v", err)
	}
	return tree
}

// sameShape reports where got departs from want in what a client can rely on:
// a key that is missing, a key want does not have, a value of another JSON
// type. Values themselves are not compared, and every element of an array is
// held to the shape of want's first.
func sameShape(t *testing.T, path string, want, got any) {
	t.Helper()
	switch expected := want.(type) {
	case map[string]any:
		actual, ok := got.(map[string]any)
		if !ok {
			t.Errorf("%s is %T, want an object", path, got)
			return
		}
		for key, value := range expected {
			if _, sent := actual[key]; !sent {
				t.Errorf("%s.%s is not sent", path, key)
				continue
			}
			sameShape(t, path+"."+key, value, actual[key])
		}
		for key := range actual {
			if _, known := expected[key]; !known {
				t.Errorf("%s.%s is sent and is not in the fixture", path, key)
			}
		}
	case []any:
		actual, ok := got.([]any)
		if !ok {
			t.Errorf("%s is %T, want an array", path, got)
			return
		}
		if len(expected) == 0 {
			return
		}
		for i, element := range actual {
			sameShape(t, fmt.Sprintf("%s[%d]", path, i), expected[0], element)
		}
	default:
		if reflect.TypeOf(want) != reflect.TypeOf(got) {
			t.Errorf("%s is %T, want %T", path, got, want)
		}
	}
}

// /me, for a person in their own home during a Maintenance window with two
// announcements running, is testdata/me.json to the letter.
func TestMeIsTheFixtureTheShellIsDrawnFrom(t *testing.T) {
	got := meResponse{
		ID:            "5c0f6f0e-3b1a-4d52-9a7e-2f4b8c1d9e10",
		WorkspaceID:   "9d2e4a71-0c5b-4f3a-8b6d-7e1f2a3c4b5d",
		WorkspaceName: "Батболд",
		WorkspaceSlug: "home-5c0f6f0e3b1a4d529a7e2f4b8c1d9e10",
		WorkspaceType: "personal",
		Name:          "Батболд",
		Email:         "batbold@example.mn",
		CreatedAt:     time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		Permissions:   []string{},
		Notices: []Notice{
			{Kind: noticeKindMaintenance, Title: "Засвар 22:00 цаг хүртэл: одоогоор зөвхөн унших боломжтой."},
			// The two kinds an announcement can also have, as the table
			// allows them (announcements_kind_check).
			{Kind: "warning", Title: "Баасан гарагт шинэчлэл хийнэ", Body: "20:00–21:00 цагт удаан байж магадгүй."},
			{Kind: "info", Title: "Шинэ хувилбар гарлаа"},
		},
	}
	if want := wireFixture(t, "me.json"); !reflect.DeepEqual(onTheWire(t, got), want) {
		t.Errorf("/me is no longer testdata/me.json, which the shell is tested against.\n got: %v\nwant: %v\n"+
			"A name the shell reads has changed: change the fixture with it, and frontends/modern/tests/me-contract.test.tsx will say what else has to.",
			onTheWire(t, got), want)
	}
}

// The 503 a write gets during Maintenance is testdata/maintenance_refusal.json
// to the letter.
func TestTheMaintenanceRefusalIsTheFixtureTheClientReads(t *testing.T) {
	message := "Засвар 22:00 цаг хүртэл: одоогоор зөвхөн унших боломжтой."
	got := readOnlyRefusal{
		Error:       message,
		Maintenance: maintenanceNotice{Active: true, Scope: "platform", Message: message},
	}
	if want := wireFixture(t, "maintenance_refusal.json"); !reflect.DeepEqual(onTheWire(t, got), want) {
		t.Errorf("the Maintenance refusal is no longer testdata/maintenance_refusal.json.\n got: %v\nwant: %v\n"+
			"frontends/modern/src/shared/api/error.ts tells this 503 from a server fault by these names.",
			onTheWire(t, got), want)
	}
}
