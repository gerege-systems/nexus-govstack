/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package oauthserver

import (
	"slices"
)

// Scope is a permission a client can ask a user to grant. Description and
// DescriptionMN are what the consent screen actually renders, so a user is
// approving something they can read rather than a bare identifier.
type Scope struct {
	Name string `json:"name"`
	// Title is the short heading the consent screen shows above Description.
	Title         string `json:"title"`
	TitleMN       string `json:"title_mn"`
	Description   string `json:"description"`
	DescriptionMN string `json:"description_mn"`
	// Sensitive scopes are called out on the consent screen.
	Sensitive bool `json:"sensitive"`
}

// SupportedScopes is the whole vocabulary. A client may not be registered with,
// nor request, anything outside it.
var SupportedScopes = []Scope{
	{Name: "openid", Title: "Identify you", TitleMN: "Таныг таних", Description: "Sign you in and confirm your identity", DescriptionMN: "Таныг нэвтрүүлж, хэн болохыг баталгаажуулна"},
	{Name: "profile", Title: "Name and account details", TitleMN: "Нэр, бүртгэлийн мэдээлэл", Description: "Read your name and account details", DescriptionMN: "Таны нэр болон бүртгэлийн мэдээллийг харна"},
	{Name: "email", Title: "Email address", TitleMN: "И-мэйл хаяг", Description: "Read your email address", DescriptionMN: "Таны и-мэйл хаягийг харна"},
	{Name: "phone", Title: "Phone number", TitleMN: "Утасны дугаар", Description: "Read your phone number", DescriptionMN: "Таны утасны дугаарыг харна"},
	{Name: "offline_access", Title: "Stay signed in", TitleMN: "Байнгын холболт", Description: "Stay signed in when you are away", DescriptionMN: "Та байхгүй үед ч холболтоо хадгална"},
	// What the person may do here, so a relying party can decide what to show
	// them without keeping its own copy of this platform's org chart. Grafana
	// is the first consumer: it maps `platform_admin` onto its own server
	// administrator, which is how the person who set this deployment up ends up
	// owning the dashboards without a second account being created anywhere.
	//
	// Sensitive, because an application that knows a person is an
	// administrator knows which account is worth attacking.
	{Name: "roles", Title: "Your roles", TitleMN: "Байгууллага дахь эрх", Description: "Read your roles in this workspace", DescriptionMN: "Танай байгууллага дахь таны эрхийг харна", Sensitive: true},
	{Name: ScopeSend, Title: "Send to your Nexus", TitleMN: "Nexus руу илгээх", Description: "Send things into your Nexus", DescriptionMN: "Таны Nexus руу зүйл илгээх"},
}

// SupportedGrantTypes is what the token endpoint actually implements.
var SupportedGrantTypes = []string{"authorization_code", "refresh_token", "client_credentials"}

func scopeNames() []string {
	names := make([]string, 0, len(SupportedScopes))
	for _, s := range SupportedScopes {
		names = append(names, s.Name)
	}
	return names
}

// IsSupportedScope reports whether a scope is in the vocabulary above.
func IsSupportedScope(name string) bool {
	return slices.ContainsFunc(SupportedScopes, func(s Scope) bool { return s.Name == name })
}

// LookupScope returns the descriptions for a scope name.
func LookupScope(name string) (Scope, bool) {
	for _, s := range SupportedScopes {
		if s.Name == name {
			return s, true
		}
	}
	return Scope{}, false
}
