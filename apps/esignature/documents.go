package main

import (
	"crypto/x509"
	"encoding/pem"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gerege-systems/eid-mongolia-sdk-go/pades"
	"github.com/gerege-systems/nexus-govstack/backend/pkg/blocksdk"
	"github.com/go-chi/chi/v5"
)

// maxDocument is the SDK's: a signature is added to it, and has to fit.
const maxDocument = 10 << 20

type documentView struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Title     string    `json:"title"`
	Code      string    `json:"verificationCode,omitempty"`
	Message   string    `json:"message,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// While the person has not answered.
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	SignedAt  *time.Time `json:"signedAt,omitempty"`
	// Certificate is the signer's.
	Certificate string `json:"certificate,omitempty"`
}

// createDocument has a person sign a PDF on their phone.
func (e *esignature) createDocument(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	var body struct {
		IndividualID string            `json:"individualId"`
		Pseudonym    string            `json:"pseudonym"`
		Title        string            `json:"title"`
		Document     []byte            `json:"document"`
		Reason       string            `json:"reason"`
		Language     string            `json:"language"`
		Visible      *pades.Appearance `json:"visible"`
		Notify       *contact          `json:"notify"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	title := strings.TrimSpace(body.Title)
	text := c.Name + ": " + title
	switch {
	case (body.IndividualID == "") == (body.Pseudonym == ""):
		invalid(w, "name the person by individualId or by pseudonym")
		return
	case body.IndividualID != "" && !e.provider.knows(body.IndividualID):
		invalid(w, "individualId is the person's civil registration number")
		return
	case title == "" || strings.ContainsAny(title, "/\\\r\n") || utf8.RuneCountInString(text) > maxText:
		invalid(w, "title is the document's name, which the person reads on their phone after your system's name; the two together have at most 60 characters, and no slashes")
		return
	case body.Language != "" && body.Language != "mn" && body.Language != "en":
		invalid(w, "language is mn or en")
		return
	case utf8.RuneCountInString(body.Reason) > 120:
		invalid(w, "reason has at most 120 characters")
		return
	case !e.reachable(w, body.Notify):
		return
	}
	at := pades.Appearance{X: 36, Y: 36, Width: 220, Height: 64}
	if body.Visible != nil {
		at = *body.Visible
	}
	// Whether it can be signed at all is found out before the phone rings.
	if _, err := pades.SuggestPlacement(body.Document, at); err != nil && (body.Visible != nil || pades.ErrorCode(err) != pades.CodeRequestInvalid) {
		unreadable(w, err)
		return
	}
	where, arg := "pseudonym", any(tidy(body.Pseudonym))
	if body.IndividualID != "" {
		where, arg = "national_print", e.print(body.IndividualID)
	}
	s, err := e.signerBy(r.Context(), where, arg)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	var known *holder
	switch {
	case s != nil:
		body.IndividualID, known = s.individual, s.holder
	case body.IndividualID == "":
		missing(w, "pseudonym")
		return
	}
	q := &request{kind: kindDocument, signatureType: withDevice, order: order{Individual: body.IndividualID, Text: text, Title: title, Language: body.Language,
		Reason: body.Reason, Visible: body.Visible, Contact: body.Notify}}
	if err := e.start(r.Context(), c, q, known, body.Document); err != nil {
		if pades.ErrorCode(err) != "" {
			unreadable(w, err)
		} else {
			e.refuse(w, r, err)
		}
		return
	}
	blocksdk.Answer(w, http.StatusCreated, view(q))
}

func unreadable(w http.ResponseWriter, err error) {
	code := pades.ErrorCode(err)
	why := map[string]string{
		pades.CodePDFInvalid: "document is not a PDF that can be read", pades.CodePDFEncrypted: "the PDF is encrypted: take its protection off first",
		pades.CodePDFTooLarge: "a document has at most 9.75 MB", pades.CodePDFNoSignature: "the PDF has no signature",
		pades.CodePDFLocked: "the PDF was closed to further signatures", pades.CodePDFForeignSignature: "the PDF has a signature that is not of the national authority's, or is not whole",
	}[code]
	if why == "" {
		why = "the document cannot be worked on"
	}
	blocksdk.Fail(w, http.StatusUnprocessableEntity, first(code, "PDF_INVALID"), why)
}

func view(q *request) documentView {
	v := documentView{ID: q.id, Status: q.status, Title: q.order.Title, Message: q.message, CreatedAt: q.created}
	if q.status == "waiting" {
		if v.Code = q.code; q.step == "finish" {
			v.Status = "finishing" // the person's part is over
			v.Code = ""
		} else {
			v.ExpiresAt = &q.expires
		}
	}
	return v
}

func (e *esignature) documentIn(w http.ResponseWriter, r *http.Request, c blocksdk.Client) *request {
	q, err := e.requestBy(r.Context(), `id = $1 AND client_id = $2 AND kind = 'document'`, chi.URLParam(r, "id"), c.ID)
	if err != nil {
		blocksdk.Broken(w, r, err)
		return nil
	}
	if q == nil {
		missing(w, "document of yours")
	}
	return q
}

func (e *esignature) readDocument(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	q := e.documentIn(w, r, c)
	if q == nil {
		return
	}
	v := view(q)
	if q.status == "signed" {
		got, err := e.resultOf(r.Context(), q.id)
		if err != nil {
			blocksdk.Broken(w, r, err)
			return
		}
		v.SignedAt, v.Certificate = &got.At, pemOf(got.Certificate)
	}
	blocksdk.Answer(w, http.StatusOK, v)
}

func (e *esignature) downloadDocument(w http.ResponseWriter, r *http.Request, c blocksdk.Client) {
	q := e.documentIn(w, r, c)
	if q == nil {
		return
	}
	if q.status != "signed" {
		blocksdk.Fail(w, http.StatusConflict, "NOT_SIGNED", "the document is not signed")
		return
	}
	var sealed, file []byte
	err := e.DB().QueryRow(r.Context(), `SELECT file_sealed FROM requests WHERE id = $1`, q.id).Scan(&sealed)
	if err == nil {
		file, err = e.Open(sealed, "file:"+q.id)
	}
	if err != nil {
		blocksdk.Broken(w, r, err)
		return
	}
	name := strings.TrimSuffix(q.order.Title, ".pdf") + ".pdf"
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	_, _ = w.Write(file) // the client went away
}

type signatureView struct {
	Status string `json:"status"`
	// Signer and IndividualID are the certificate's.
	Signer           string     `json:"signer,omitempty"`
	IndividualID     string     `json:"individualId,omitempty"`
	SignedAt         *time.Time `json:"signedAt,omitempty"`
	Level            string     `json:"level,omitempty"`
	CertificateLevel string     `json:"certificateLevel,omitempty"`
	Reason           string     `json:"reason,omitempty"`
	Problems         []string   `json:"problems"`
}

// verifyDocument checks every signature in a PDF. The PDF is not kept, and
// nothing of it leaves the block.
func (e *esignature) verifyDocument(w http.ResponseWriter, r *http.Request, _ blocksdk.Client) {
	var body struct {
		Document []byte `json:"document"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	t := e.provider.trust()
	report, err := pades.ValidatePDF(r.Context(), body.Document, pades.ValidateOptions{Roots: t.rootsDER, Intermediates: t.chainDER, Issuers: t.chainDER, HTTPClient: t.http})
	if err != nil {
		unreadable(w, err)
		return
	}
	found := make([]signatureView, len(report.Signatures))
	for n, s := range report.Signatures {
		found[n] = signatureView{Status: string(s.Indication), Signer: s.SignerName, IndividualID: s.CivilID, SignedAt: s.SigningTime, Level: s.SignatureLevel,
			CertificateLevel: s.CertificateLevel, Reason: s.Reason, Problems: append([]string{}, s.Problems...)}
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"valid": report.Indication == pades.Valid, "status": string(report.Indication), "signatures": found})
}

// verifySignature checks a signature on a hash, as signResponse gave it.
func (e *esignature) verifySignature(w http.ResponseWriter, r *http.Request, _ blocksdk.Client) {
	var body struct {
		Hash        []byte `json:"hash"`
		HashType    string `json:"hashType"`
		Signature   []byte `json:"signature"`
		Certificate string `json:"certificate"`
		Stamp       []byte `json:"signatureTimestamp"`
	}
	if !blocksdk.Read(w, r, &body) {
		return
	}
	hash, ok := hashTypes[body.HashType]
	block, _ := pem.Decode([]byte(body.Certificate))
	if !ok || len(body.Hash) != hash.Size() || len(body.Signature) == 0 || block == nil {
		invalid(w, "hash, hashType, signature and certificate are needed, as /v1/sign/response gives them")
		return
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		invalid(w, "certificate is not one")
		return
	}
	t := e.provider.trust()
	v := signatureView{Status: string(pades.Valid), Problems: []string{}}
	wrong := func(problem string) { v.Status, v.Problems = string(pades.Invalid), append(v.Problems, problem) }
	if !made(c.PublicKey, body.Hash, hash, body.Signature) {
		wrong("the signature is not on this hash, or not of this certificate")
	}
	at := time.Now()
	if len(body.Stamp) > 0 {
		if stamped, err := stampedAt(body.Stamp, body.Signature, t.authority); err != nil {
			wrong("signatureTimestamp is not a time stamp on this signature")
		} else {
			at, v.SignedAt = stamped, &stamped
		}
	}
	id, err := t.person(c, at)
	if err != nil {
		wrong("the certificate was not a citizen's for signatures at that time")
	} else {
		v.IndividualID, v.Signer = id, strings.TrimSpace(c.Subject.CommonName)
		over, err := e.provider.revoked(r.Context(), c)
		if v.Status == string(pades.Valid) && (over || err != nil) {
			// The authority says that it is over, not since when.
			v.Status = string(pades.Indeterminate)
			v.Problems = append(v.Problems, map[bool]string{true: "the certificate has been revoked since, or before", false: "the authority does not answer whether the certificate was revoked"}[over])
		}
	}
	blocksdk.Answer(w, http.StatusOK, map[string]any{"valid": v.Status == string(pades.Valid), "status": v.Status, "signatures": []signatureView{v}})
}
