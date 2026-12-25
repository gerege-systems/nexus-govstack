package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type settings struct {
	// identity says whose an access token is: without it nobody but a system
	// and the block's own administrators can ask for anything of their own.
	identity neighbour
	// consents is asked before records are used by a grant that wants a consent.
	consents consents
	// address is where people find this block, for links that are shared.
	address string
	// scripts lets triggers run JavaScript.
	scripts bool
}

// neighbour is another block, and this one's key there.
type neighbour struct {
	url, key string
	http     *http.Client
}

func (n neighbour) set() bool { return n.url != "" }

// forTests reports whether plain HTTP will do. Unset means production.
func forTests() bool {
	e := os.Getenv("ENVIRONMENT")
	return e == "test" || e == "development"
}

func isAddress(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http" && forTests())
}

func settingsFromEnv() (settings, error) {
	near := &http.Client{Timeout: 10 * time.Second}
	s := settings{
		identity: neighbour{strings.TrimRight(os.Getenv("IDENTITY_URL"), "/"), os.Getenv("IDENTITY_KEY"), near},
		consents: consents{neighbour{strings.TrimRight(os.Getenv("CONSENT_URL"), "/"), os.Getenv("CONSENT_KEY"), near}, os.Getenv("CONSENT_ID_TYPE"), os.Getenv("CONSENT_ID_PROVIDER")},
		address:  strings.TrimRight(os.Getenv("REGISTRIES_URL"), "/"),
		scripts:  os.Getenv("REGISTRIES_SCRIPTS") == "1",
	}
	if (s.identity.url != "" || s.identity.key != "") && (!isAddress(s.identity.url) || s.identity.key == "") {
		return s, fmt.Errorf("IDENTITY_URL is the Identity block's https address, and IDENTITY_KEY a key of it")
	}
	if (s.consents.url != "" || s.consents.key != "") && (!isAddress(s.consents.url) || s.consents.key == "") {
		return s, fmt.Errorf("CONSENT_URL is the Consent block's https address, and CONSENT_KEY a key of it")
	}
	if s.address != "" && !isAddress(s.address) {
		return s, fmt.Errorf("REGISTRIES_URL is this block's own https address")
	}
	return s, nil
}

// whose asks the Identity block for the number of the person that a token is
// of; "" when it is nobody's, or the person did not agree to the scope.
func (n neighbour) whose(ctx context.Context, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url+"/oauth/introspect", strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+n.key)
	res, err := n.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the Identity block answered %d", res.StatusCode)
	}
	var who struct {
		Active     bool   `json:"active"`
		Individual string `json:"individual_id"`
		Scope      string `json:"scope"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&who); err != nil {
		return "", err
	}
	// A token for signing has the number too, and was not given for this.
	if !who.Active || !strings.Contains(" "+who.Scope+" ", " registries ") {
		return "", nil
	}
	return who.Individual, nil
}
