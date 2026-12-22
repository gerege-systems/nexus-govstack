/*
 * Gerege Nexus
 * Copyright (c) 2026 Gerege Systems Development Team, Gerege Nomadica Foundation
 * SPDX-License-Identifier: Apache-2.0
 *
 * The two letters an address change sends, as HTML: the gateway's body is
 * HTML, so plain text lost its line breaks. The code letter is laid out the
 * way mail clients recognise a verification code (Gmail's «Copy code»): a
 * title that says so and the code alone, large, on its own line.
 */

package profile

import (
	"bytes"
	"html/template"
	"strconv"
)

// Colours carry a letter each: a six-digit one would read as a code to a
// test (and a person) looking for the first six digits.
var letter = template.Must(template.New("letter").Parse(`<!doctype html>
<html><body style="margin:0;padding:24px 12px;background:#f1f5f9;font-family:Arial,Helvetica,sans-serif;color:#1e293b">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0"><tr><td align="center">
<table role="presentation" width="600" cellpadding="0" cellspacing="0" style="max-width:600px;width:100%">
<tr><td style="padding:0 4px 12px;font-size:22px;font-weight:bold;color:#1d4ed8">{{.Brand}}</td></tr>
<tr><td style="background:#2563eb;padding:40px 32px 28px;border-radius:8px 8px 0 0;color:#ffffff;font-size:26px">{{.Title}}</td></tr>
<tr><td style="background:#f8fafc;padding:28px 32px;border:1px solid #e2e8f0;border-top:0;border-radius:0 0 8px 8px;font-size:15px;line-height:1.55">
<p style="margin:0 0 16px">Сайн байна уу,</p>
<p style="margin:0 0 16px">{{.Lede}}</p>
{{if .Code}}<p style="margin:24px 0;text-align:center;font-size:32px;font-weight:bold;letter-spacing:6px;color:#0f172a">{{.Code}}</p>{{end}}
<p style="margin:0 0 16px">{{.Warn}} <b>{{.Bold}}</b></p>
<p style="margin:0 0 16px;color:#475569">{{.Why}}</p>
<p style="margin:0 0 4px">Хүндэтгэсэн,</p>
<p style="margin:0 0 24px">{{.Brand}}</p>
<p style="margin:0;padding-top:16px;border-top:1px solid #e2e8f0;font-size:13px;color:#64748b">{{.English}}</p>
</td></tr></table>
</td></tr></table>
</body></html>`))

type letterData struct {
	Brand, Title, Lede, Code, Warn, Bold, Why, English string
}

func render(d letterData) string {
	var b bytes.Buffer
	_ = letter.Execute(&b, d) // a fixed template over strings: it cannot fail
	return b.String()
}

// codeLetter is the letter with the code that proves the address is the person's.
func codeLetter(brand, email, code string, minutes int) string {
	return render(letterData{
		Brand: brand,
		Title: "Баталгаажуулах код",
		Lede:  "Таны " + brand + " дансанд " + email + " хаягийг холбох хүсэлт ирлээ. Таны баталгаажуулах код:",
		Code:  code,
		Warn:  "Код " + strconv.Itoa(minutes) + " минутын дотор хүчинтэй. Та өөрөө хүсээгүй бол энэ захиаг үл тоомсорлоно уу.",
		Bold:  "Кодыг хэнд ч бүү дамжуул, бүү хэл.",
		Why:   "Энэ хаягийг " + brand + " дансны и-мэйл болгохоор оруулсан тул энэ захиа танд ирлээ.",
		English: "Your " + brand + " verification code is " + code + ". It is valid for " + strconv.Itoa(minutes) +
			" minutes. Do not forward or give this code to anyone. If you did not ask for it, ignore this e-mail.",
	})
}

// changedLetter tells the old address that the account has moved on.
func changedLetter(brand, email string) string {
	return render(letterData{
		Brand: brand,
		Title: "И-мэйл хаяг солигдлоо",
		Lede:  "Таны " + brand + " дансны и-мэйл " + email + " болж солигдлоо.",
		Warn:  "Та өөрөө солиогүй бол",
		Bold:  "яаралтай холбогдоно уу.",
		Why:   "Энэ хаяг уг дансны өмнөх и-мэйл байсан тул энэ захиа танд ирлээ.",
		English: "The e-mail address of your " + brand + " account is now " + email +
			". If this was not you, get in touch at once.",
	})
}
