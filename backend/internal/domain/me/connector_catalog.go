/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

// ConnectorDef is one service Nexus offers to connect: its own remote MCP
// server, and how a person signs in to it.
//
// Auth is "oauth" (the server's OAuth, discovered from the MCP address —
// connector_oauth.go), "none" (public tools, nothing to sign in to) or
// "desktop" (the Nexus desktop app's own reach: listed, not yet installable
// from the web).
//
// The addresses are each provider's published MCP endpoint. A provider that
// moves one breaks only its own row; a person can always add the new address
// as their own connector.
type ConnectorDef struct {
	Key           string
	Category      string
	Name          string
	Description   string
	DescriptionEn string
	URL           string
	Auth          string
}

var connectorCatalog = []ConnectorDef{
	{Key: "browser", Category: "system", Auth: "desktop", Name: "Browser",
		Description: "Хөтчөө холбож, туслахаар вэб хуудас уншуулж, үйлдэл хийлгэнэ.", DescriptionEn: "Connect your browser for web reading and actions."},
	{Key: "computer-use", Category: "system", Auth: "desktop", Name: "Computer Use",
		Description: "Туслах компьютерийн дэлгэцийг удирдана.", DescriptionEn: "Let the assistant control the desktop."},
	{Key: "macos-apps", Category: "system", Auth: "desktop", Name: "macOS Apps",
		Description: "Mail, Calendar, Notes зэрэг macOS-ийн аппуудтай холбогдоно.", DescriptionEn: "Connect to native macOS apps like Mail, Calendar and Notes."},

	{Key: "canva", Category: "design", Auth: "oauth", Name: "Canva", URL: "https://mcp.canva.com/mcp",
		Description: "Canva-гийн дизайн үүсгэж, засварлана.", DescriptionEn: "Create and edit Canva designs."},
	{Key: "figma", Category: "design", Auth: "oauth", Name: "Figma", URL: "https://mcp.figma.com/mcp",
		Description: "Figma-гийн дизайн, компонент, хувьсагчдыг уншина.", DescriptionEn: "Read Figma designs, components and variables."},

	{Key: "linear", Category: "project", Auth: "oauth", Name: "Linear", URL: "https://mcp.linear.app/mcp",
		Description: "Linear-ийн асуудал, төсөл, циклийг удирдана.", DescriptionEn: "Manage Linear issues, projects and cycles."},
	{Key: "atlassian", Category: "project", Auth: "oauth", Name: "Atlassian", URL: "https://mcp.atlassian.com/v1/mcp",
		Description: "Jira-гийн асуудал, Confluence-ийн хуудсыг унших, үүсгэх.", DescriptionEn: "Read and create Jira issues and Confluence pages."},

	{Key: "notion", Category: "knowledge", Auth: "oauth", Name: "Notion", URL: "https://mcp.notion.com/mcp",
		Description: "Notion-ы хуудас, өгөгдлийн санг хайж, бичнэ.", DescriptionEn: "Search and write Notion pages and databases."},
	{Key: "deepwiki", Category: "knowledge", Auth: "none", Name: "DeepWiki", URL: "https://mcp.deepwiki.com/mcp",
		Description: "GitHub-ийн нээлттэй репозиторын баримтаас асууна.", DescriptionEn: "Ask about public GitHub repositories' documentation."},
	{Key: "cloudflare-docs", Category: "knowledge", Auth: "none", Name: "Cloudflare Docs", URL: "https://docs.mcp.cloudflare.com/mcp",
		Description: "Cloudflare-ийн баримт бичгээс хайна.", DescriptionEn: "Search Cloudflare's documentation."},

	{Key: "sentry", Category: "developer", Auth: "oauth", Name: "Sentry", URL: "https://mcp.sentry.dev/mcp",
		Description: "Sentry-гийн алдаа, асуудлыг шинжилнэ.", DescriptionEn: "Investigate Sentry errors and issues."},
	{Key: "vercel", Category: "developer", Auth: "oauth", Name: "Vercel", URL: "https://mcp.vercel.com",
		Description: "Vercel-ийн төсөл, deploy, лог.", DescriptionEn: "Vercel projects, deployments and logs."},
	{Key: "stripe", Category: "payments", Auth: "oauth", Name: "Stripe", URL: "https://mcp.stripe.com",
		Description: "Stripe-ийн харилцагч, төлбөр, нэхэмжлэл.", DescriptionEn: "Stripe customers, payments and invoices."},
	{Key: "intercom", Category: "communication", Auth: "oauth", Name: "Intercom", URL: "https://mcp.intercom.com/mcp",
		Description: "Intercom-ын харилцан яриа, харилцагчийг хайна.", DescriptionEn: "Search Intercom conversations and contacts."},
}

func catalogConnector(key string) (ConnectorDef, bool) {
	for _, d := range connectorCatalog {
		if d.Key == key {
			return d, true
		}
	}
	return ConnectorDef{}, false
}
