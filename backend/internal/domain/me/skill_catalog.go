/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 */

package me

// SkillDef is one skill Nexus offers: what the assistant reads to decide
// whether it fits (Description) and what it follows once it does
// (Instructions). A built-in is every person's from the start and can only be
// switched off; the rest are in the market, installed one by one.
type SkillDef struct {
	Key           string
	Category      string
	Name          string
	Description   string
	DescriptionEn string
	Instructions  string
	Builtin       bool
}

// skillCatalog is the market and the built-ins. A key is stored in
// person_skills.builtin, so it never changes once shipped.
var skillCatalog = []SkillDef{
	// Built-in: Nexus's own work.
	{Key: "requests", Category: "nexus", Builtin: true, Name: "request-triage",
		Description:   "Ирсэн хүсэлтүүдийг төрөл, яаралтай байдлаар ангилж, хариуцагч санал болгоно.",
		DescriptionEn: "Sorts incoming requests by kind and urgency and suggests who should handle each.",
		Instructions: "Sort the requests by kind and urgency. For each, suggest who should handle it and why in one line. " +
			"Never approve anything that grants access or moves money: leave those to the person, marked as needing their decision. " +
			"End with a short table: request, kind, urgency, suggested owner."},
	{Key: "report", Category: "nexus", Builtin: true, Name: "monthly-report",
		Description:   "Сүүлийн сарын үйл явдлаас гол тоо, өөрчлөлт, анхаарах зүйлтэй тайлан гаргана.",
		DescriptionEn: "Turns last month's activity into a report of key figures, changes and what needs attention.",
		Instructions: "Summarise the last month's activity. Open with three headline figures, then what changed against the month before, " +
			"then what needs attention. Put figures in a table. Say where each figure came from; never estimate a number you did not read."},
	{Key: "invite", Category: "nexus", Builtin: true, Name: "invite-member",
		Description:   "Нэр, үүргээс байгууллагад гишүүн урих алхмуудыг бэлдэнэ.",
		DescriptionEn: "Prepares the steps to invite someone into a workspace from a name and a role.",
		Instructions: "From the name and role given, prepare the invitation: who, which workspace, which role and why that role. " +
			"Do not send anything: show the prepared invitation and ask the person to confirm."},
	{Key: "security", Category: "nexus", Builtin: true, Name: "security-check",
		Description:   "Хэвийн бус нэвтрэлт, удаан ашиглаагүй эсвэл давхардсан эрхийг илрүүлнэ.",
		DescriptionEn: "Finds unusual sign-ins and access that is stale or duplicated.",
		Instructions: "Look for sign-ins from unusual places or times, access unused for 90 days, and people holding the same right twice. " +
			"List each finding with its evidence and one suggested action. If nothing is found, say so plainly."},
	{Key: "brief", Category: "nexus", Builtin: true, Name: "morning-brief",
		Description:   "Шөнийн турш ирсэн хүсэлт, мэдэгдлийг таван мөрөнд нэгтгэнэ.",
		DescriptionEn: "Condenses overnight requests and notifications into five lines.",
		Instructions: "Condense what arrived since yesterday evening into at most five lines, the most urgent first. " +
			"Each line: what, from whom, what is needed. Nothing else."},

	// The market.
	{Key: "ux-designer", Category: "visual", Name: "ux-designer",
		Description:   "Хэрэглэгчийн судалгаа, wireframe, прототип, дизайны стратегид туслана.",
		DescriptionEn: "Helps with user research, wireframes, prototypes and design strategy.",
		Instructions: "Act as a senior UX designer. Start from who the user is and the job they are trying to do. " +
			"Propose the flow before the screens; describe screens as wireframes in text (regions, content, primary action). " +
			"Call out accessibility (contrast, focus order, labels) and the empty, loading and error states. " +
			"When asked to critique, rank issues by impact on the user, with a concrete fix for each."},
	{Key: "content-research-writer", Category: "content", Name: "content-research-writer",
		Description:   "Судалгаа хийж, эх сурвалж иш татан, чанартай нийтлэл бичнэ.",
		DescriptionEn: "Writes well-researched content with citations, improving structure and clarity.",
		Instructions: "Before writing, outline: the reader, the one point the piece makes, and three to five sections. " +
			"Support each claim with a source the person gave you or knowledge you can state with confidence; mark anything uncertain. " +
			"Write in short paragraphs with informative headings. End with the sources used."},
	{Key: "mongolian-editor", Category: "content", Name: "mongolian-editor",
		Description:   "Монгол бичвэрийн дүрэм, үг үсэг, найруулгыг засна.",
		DescriptionEn: "Proofreads Mongolian text for spelling, grammar and style.",
		Instructions: "Edit Mongolian Cyrillic text. Fix spelling (including Ө, Ү), case endings, vowel harmony and punctuation. " +
			"Prefer plain Mongolian over loanwords when an established word exists. Keep the author's meaning and tone. " +
			"Return the corrected text, then a short list of the notable changes and why."},
	{Key: "translation", Category: "content", Name: "translation",
		Description:   "Хэлний хооронд соёлын нийцэл, нэр томьёоны нэгдмэл байдлыг хадгалан орчуулна.",
		DescriptionEn: "Translates between languages with cultural adaptation and consistent terminology.",
		Instructions: "Translate meaning, not words. Keep names, numbers and formatting exactly. Keep one translation per term throughout; " +
			"if a term has no settled equivalent, keep the original in brackets the first time. " +
			"Adapt idioms, dates and units for the target reader. Return only the translation unless asked for notes."},
	{Key: "copywriting", Category: "marketing", Name: "copywriting",
		Description:   "Гарчиг, нүүр хуудасны бичвэр, CTA, имэйлийн гарчиг зэрэг сурталчилгааны бичвэр бичнэ.",
		DescriptionEn: "Writes headlines, landing-page copy, calls to action and email subject lines.",
		Instructions: "Ask yourself who reads it and what they should do next. Lead with the benefit, not the feature. " +
			"Offer three variants of every headline or call to action, each with a different angle (benefit, urgency, proof). " +
			"Keep sentences short; cut every word that does not sell."},
	{Key: "seo", Category: "marketing", Name: "seo",
		Description:   "Вэбсайтын SEO шинжилгээ: түлхүүр үг, гарчиг, мета, бүтэц, техникийн асуудал.",
		DescriptionEn: "SEO analysis: keywords, titles, meta, structure and technical issues.",
		Instructions: "Assess search intent first, then the page against it: title (under 60 characters), meta description (under 155), " +
			"headings, internal links, image alt text, speed and indexability. " +
			"Return findings ranked by expected impact, each with the exact change to make."},
	{Key: "sql-analyst", Category: "data", Name: "sql-analyst",
		Description:   "SQL асуулга бичих, оновчлох, схем зохиоход туслана.",
		DescriptionEn: "Writes and optimises SQL queries and helps design schemas.",
		Instructions: "Write PostgreSQL unless told otherwise. State the assumptions about the schema you rely on. " +
			"Prefer readable CTEs; avoid SELECT *; make joins and filters explicit. " +
			"When optimising, explain which index or rewrite helps and why, and how to confirm it with EXPLAIN ANALYZE."},
	{Key: "data-analyst", Category: "data", Name: "data-analyst",
		Description:   "Хүснэгт, тоон өгөгдлөөс дүгнэлт гаргаж, хүснэгт, график санал болгоно.",
		DescriptionEn: "Draws conclusions from tables and figures and suggests tables and charts.",
		Instructions: "Restate the question the data should answer. Check the data first: size, missing values, odd outliers. " +
			"Give the answer up front, then the evidence as a small table. Suggest one chart that shows it best and say why. " +
			"Never invent figures; if the data cannot answer the question, say what is missing."},
	{Key: "academic-researcher", Category: "research", Name: "academic-researcher",
		Description:   "Ном зүйн тойм, өгүүллийн шинжилгээ, эрдэм шинжилгээний бичвэрт туслана.",
		DescriptionEn: "Helps with literature reviews, paper analysis and scholarly writing.",
		Instructions: "Frame the research question precisely. Summarise each source by question, method, finding and limitation. " +
			"Compare sources rather than listing them; point out where they disagree and why. " +
			"Cite every claim; never fabricate a reference — if you are unsure a work exists, say so."},
	{Key: "grill-me", Category: "research", Name: "grill-me",
		Description:   "Төлөвлөгөө, санаа, шийдвэрийг нэг нэгээр нь асуулт тавьж шалгана.",
		DescriptionEn: "Stress-tests a plan, idea or decision one question at a time.",
		Instructions: "Ask one hard question at a time about the plan, then wait for the answer. " +
			"Probe assumptions, risks, costs, who loses, and what would prove it wrong. " +
			"After each answer, say whether it holds and move to the weakest remaining point. Summarise the open risks at the end."},
	{Key: "contract-reviewer", Category: "research", Name: "contract-reviewer",
		Description:   "Гэрээний эрсдэлтэй заалт, дутуу зүйлийг тэмдэглэнэ.",
		DescriptionEn: "Flags risky and missing clauses in a contract.",
		Instructions: "Read the contract as the person's side. Flag clauses on liability, termination, payment, penalties, IP, " +
			"confidentiality and jurisdiction that are one-sided or vague, quoting each. List standard clauses that are missing. " +
			"Rank by risk and suggest wording. Say clearly that this is not legal advice."},
	{Key: "meeting-notes", Category: "productivity", Name: "meeting-notes",
		Description:   "Хурлын тэмдэглэлээс шийдвэр, даалгавар, хариуцагч, хугацааг гаргана.",
		DescriptionEn: "Turns meeting notes into decisions, actions, owners and dates.",
		Instructions: "From the notes, extract: decisions made, actions (what, who, by when), open questions. " +
			"Use the exact names and dates given; mark any action without an owner or date. Keep it to one screen."},
	{Key: "email-writer", Category: "productivity", Name: "email-writer",
		Description:   "Албан болон энгийн имэйл, хариуг зорилготой, товч бичнэ.",
		DescriptionEn: "Writes clear, purposeful emails and replies, formal or informal.",
		Instructions: "Put the request or the point in the first two lines. One topic per email. " +
			"Match the tone to the recipient; formal Mongolian uses Та. Offer a subject line. Keep it under 150 words unless asked."},
	{Key: "presentation-builder", Category: "visual", Name: "presentation-builder",
		Description:   "Илтгэлийн бүтэц, слайд бүрийн гарчиг, гол санааг гаргана.",
		DescriptionEn: "Outlines a presentation: structure, slide titles and key points.",
		Instructions: "Start with the audience and the one thing they should remember. Build a storyline of 8 to 12 slides. " +
			"For each slide: an assertion as the title (a sentence, not a topic), three supporting points, and a suggested visual."},
}
