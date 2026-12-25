package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/google/uuid"
)

// consents is the Consent block, and how people are known there: the type and
// provider that the portal gives with their numbers.
type consents struct {
	neighbour
	kind, provider string
}

// needsConsent is that a request cannot go on before the Consent block was asked. It is
// asked outside of any transaction, since it can take long.
type needsConsent struct{ agreement string }

func (needsConsent) Error() string { return "a consent has to be checked" }

// consented is what the Consent block has said yes to, for one request.
type consented struct{ agreement, consent, about string }

var errNoConsent = problem{status: http.StatusForbidden, code: "NO_CONSENT", message: "there is no consent in force: " + headerConsent + " is its number, and " + headerPersonAbout + " whose data it is for"}

// askConsent checks the consent that a request names for what a grant wants, and
// notes it in the request.
func (g *registries) askConsent(r *request, agreement string) error {
	if r.consent == "" || r.about == "" {
		return errNoConsent
	}
	ok, err := g.consents.holds(r.Context(), r.consent, agreement, r.about)
	if err != nil {
		return err
	}
	if !ok {
		return errNoConsent
	}
	r.consented = consented{agreement, r.consent, r.about}
	return nil
}

var errAbsent = errors.New("the Consent block does not have it")

func (c consents) call(ctx context.Context, method, path, individual string, body, dst any) error {
	var sent io.Reader
	if body != nil {
		sent = bytes.NewReader(encode(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, sent)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	if individual != "" {
		req.Header.Set("X-ConsentBB-IndividualId", individual)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return problem{status: http.StatusServiceUnavailable, code: "CONSENT_UNAVAILABLE", message: "the Consent block does not answer, and nothing is shown without it"}
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return errAbsent
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("the Consent block answered %d", res.StatusCode) // the address has the number of a consent
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(dst)
}

type consentRecord struct {
	ID        string `json:"id"`
	Agreement struct {
		ID string `json:"id"`
	} `json:"dataAgreement"`
	Individual struct {
		ID string `json:"id"`
	} `json:"individual"`
}

// holds reports whether a consent is in force, to this agreement, and of the
// person with this number.
func (c consents) holds(ctx context.Context, id, agreement, number string) (bool, error) {
	// It goes into an address, so nothing but such a number does.
	if isNumber := uuid.Validate(id) == nil; !isNumber {
		return false, nil
	}
	given := uuid.MustParse(id)
	var one struct {
		Record consentRecord `json:"consentRecord"`
	}
	if err := c.call(ctx, http.MethodGet, "/service/verification/consent-record/"+given.String()+"/", "", nil, &one); errors.Is(err, errAbsent) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if one.Record.Agreement.ID != agreement || one.Record.Individual.ID == "" {
		return false, nil
	}
	// It was given once. Whether it still is, only this list says.
	var now struct {
		Records []consentRecord `json:"consentRecords"`
	}
	if err := c.call(ctx, http.MethodGet, "/service/verification/consent-records/?dataAgreementId="+url.QueryEscape(agreement), one.Record.Individual.ID, nil, &now); err != nil {
		return false, err
	}
	inForce := false
	for _, r := range now.Records {
		inForce = inForce || r.ID == given.String() && r.Individual.ID == one.Record.Individual.ID
	}
	if !inForce {
		return false, nil
	}
	// The same number gives the same id: so the consent is seen to be this
	// person's, and not another's that somebody has at hand.
	individual := map[string]any{"externalId": number}
	if c.kind != "" {
		individual["externalIdType"] = c.kind
	}
	if c.provider != "" {
		individual["identityProviderId"] = c.provider
	}
	var who struct {
		Individual struct {
			ID string `json:"id"`
		} `json:"individual"`
	}
	if err := c.call(ctx, http.MethodPost, "/service/individual/", "", map[string]any{"individual": individual}, &who); err != nil {
		return false, err
	}
	return who.Individual.ID == one.Record.Individual.ID, nil
}
