/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package nexus

import "testing"

func TestANotificationLinkIsAPathOnThisSite(t *testing.T) {
	for link, ok := range map[string]bool{
		"": true, "/": true, "/apps/lease/42?tab=docs#top": true,
		"//evil.mn": false, "/\\evil.mn": false, "https://evil.mn/": false, "javascript:alert(1)": false,
		"apps/x": false, "/a b": false, "/a\tb": false, "/a\\b": false, "/\x00": false,
	} {
		if err := ValidateNotificationLink(link); (err == nil) != ok {
			t.Errorf("ValidateNotificationLink(%q) = %v; want ok=%v", link, err, ok)
		}
	}
}

func TestANotificationNeedsItsKeyAndAMongolianText(t *testing.T) {
	good := Notification{UserID: "u", App: "io.app", Key: "k", Kind: "x",
		Title: map[string]string{"mn": "a"}, Body: map[string]string{"mn": "b"}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Notification){
		"no key":        func(n *Notification) { n.Key = "" },
		"no mn title":   func(n *Notification) { n.Title = map[string]string{"en": "a"} },
		"no mn body":    func(n *Notification) { n.Body = map[string]string{"mn": " "} },
		"bad locale":    func(n *Notification) { n.Title = map[string]string{"mn": "a", "xx": "b"} },
		"bad kind":      func(n *Notification) { n.Kind = "Lease Expiring" },
		"no user":       func(n *Notification) { n.UserID = "" },
		"external link": func(n *Notification) { n.Link = "//evil.mn" },
	} {
		n := good
		change(&n)
		if n.Validate() == nil {
			t.Errorf("%s: Validate accepted it", name)
		}
	}
}
