package sign

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A revocation responder that never answers cost twenty
// seconds a signature: once it has timed out it is not asked again for a while,
// and pades falls back to the CRL at once; other hosts are still asked.
func TestAHostThatTimedOutIsNotWaitedOnAgain(t *testing.T) {
	asked := map[string]int{}
	tr := &timedTransport{dead: map[string]time.Time{}, next: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		asked[r.URL.Host]++
		if r.URL.Host == "ocsp.dead.example" {
			return nil, context.DeadlineExceeded
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	get := func(url string) error {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		resp, err := tr.RoundTrip(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		return err
	}
	if err := get("http://ocsp.dead.example/"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("first ask: %v", err)
	}
	if err := get("http://ocsp.dead.example/"); !errors.Is(err, errHostDown) || asked["ocsp.dead.example"] != 1 {
		t.Errorf("second ask: %v after %d calls; want skipped", err, asked["ocsp.dead.example"])
	}
	if err := get("https://crl.eidmongolia.mn/MNICA-2022.crl"); err != nil || asked["crl.eidmongolia.mn"] != 1 {
		t.Errorf("another host was not asked: %v", err)
	}
}

// ocsp.esign.gov.mn does not exist: it is never asked, not even once.
func TestTheDeadNationalOCSPIsNeverAsked(t *testing.T) {
	asked := 0
	tr := &timedTransport{dead: map[string]time.Time{}, next: roundTripFunc(func(*http.Request) (*http.Response, error) {
		asked++
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}
	req, _ := http.NewRequest(http.MethodPost, "http://ocsp.esign.gov.mn/", nil)
	resp, err := tr.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, errHostDown) || asked != 0 {
		t.Errorf("ocsp.esign.gov.mn answered %v after %d calls; want never asked", err, asked)
	}
}
