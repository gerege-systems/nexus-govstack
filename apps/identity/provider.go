package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
)

// provider is the system that knows who people are. This block keeps no
// register of its own: it asks the provider, and what comes back is what the
// provider vouches for. eidMongolia is one; another country's is another type
// with these methods.
type provider interface {
	// acr is how strongly its answer identifies a person, as one of GovStack's
	// authentication context classes.
	acr() string
	// amr is what the person proved it with, for the services.
	amr() []string
	// factors are the ways to prove it that link-transaction lists.
	factors() [][]authFactor
	// claims are the attributes it can say.
	claims() []string
	// knows reports whether id has the form of the provider's own identifiers.
	knows(id string) bool
	// ask sends the request to the person's phone. A person that the provider
	// has not got is errNoSuchPerson.
	ask(ctx context.Context, id, text string) (begun, error)
	// show starts a request that whoever scans link approves. With callback it is
	// for the phone the page is open on: app opens the provider's application
	// there, which comes back to callback. Without app it is still to be scanned.
	show(ctx context.Context, text, callback string) (begun, error)
	// link is what the QR code says now, for a request that show started.
	link(state []byte) (string, error)
	// app is the address that opens the application on the same phone, if any.
	app(state []byte) string
	// returned is state with the proof the application came back with, or nil
	// when it is another request's.
	returned(state []byte, session, proof string) []byte
	// back reports whether the application came back with its proof.
	back(state []byte) bool
	// result is what has become of a request.
	result(ctx context.Context, state []byte) (outcome, *evidence, error)
	// answer checks what a person typed into a wallet. A provider whose secrets
	// never leave the person's phone asks there, and waits for it.
	answer(ctx context.Context, id, text string, given challenge) (*evidence, error)
}

type outcome int

const (
	waiting outcome = iota
	approved
	refused
	expired
)

// begun is a request that has been made. state is the provider's own.
type begun struct {
	state   []byte
	code    string // shown in both places, for the person to compare
	expires time.Time
}

// evidence is who a person is and what the provider says of them, by the names
// of OpenID Connect's claims. "name#en" is a name in another language.
type evidence struct {
	id         string
	register   string // the other number the provider knows them by, if it said so
	attributes map[string]string
}

// is reports whether number is one of the person's own.
func (e *evidence) is(number string) bool {
	return number != "" && (number == e.id || number == e.register)
}

type authFactor struct {
	Type string `json:"type"`
}

type challenge struct {
	AuthFactorType string `json:"authFactorType"`
	Challenge      string `json:"challenge"`
	Format         string `json:"format"`
}

var (
	errNoSuchPerson = errors.New("the provider has no such person")
	errNotProven    = errors.New("the person did not prove who they are")
)

// maxText is what fits on the phone's screen.
const maxText = 60

func clip(text string) string {
	if r := []rune(text); len(r) > maxText {
		return string(r[:maxText])
	}
	return text
}

// forTests reports whether the block may do what is only for tests: serve plain
// HTTP addresses and answer for made-up people. Unset means production.
func forTests() bool {
	e := os.Getenv("ENVIRONMENT")
	return e == "test" || e == "development"
}

func providerFromEnv() (provider, error) {
	switch name := os.Getenv("IDENTITY_PROVIDER"); name {
	case "", "eidmongolia":
		return eidMongoliaFromEnv()
	case "test":
		if !forTests() {
			return nil, errors.New("IDENTITY_PROVIDER=test is only for ENVIRONMENT=test or development: it lets anybody in as anybody")
		}
		return testProvider{}, nil
	default:
		return nil, fmt.Errorf("IDENTITY_PROVIDER %q is not known", name)
	}
}

// testProvider has made-up people, whose PIN is "password" and who approve
// whatever they are asked two seconds later. The first is GovStack's tests'.
type testProvider struct{}

var testPeople = map[string]evidence{
	"05a5eecd-8b70-480d-9662-b2e63e4bafdb": {attributes: map[string]string{
		"name": "Сорил Иргэн", "given_name": "Иргэн", "family_name": "Сорил", "gender": "female", "birthdate": "1990-05-17", claimGerege: "1000000017",
		"name#en": "Soril Irgen", "given_name#en": "Irgen", "family_name#en": "Soril"}},
	"100000000001": {attributes: map[string]string{
		"name": "Жишээ Хүүхэд", "given_name": "Хүүхэд", "family_name": "Жишээ", "gender": "male", "birthdate": "2015-01-02"}},
}

func (testProvider) acr() string             { return "idbb:acr:static-code" }
func (testProvider) amr() []string           { return []string{"pin"} }
func (testProvider) factors() [][]authFactor { return [][]authFactor{{{Type: "PIN"}}} }
func (testProvider) claims() []string {
	return slices.DeleteFunc(slices.Clone(knownClaims), func(c string) bool { return c == claimNumber })
}
func (testProvider) knows(id string) bool { return id != "" }

func (testProvider) begin(id string) begun {
	return begun{state: []byte(time.Now().Add(2*time.Second).Format(time.RFC3339Nano) + " " + id), code: "12345", expires: time.Now().Add(2 * time.Minute)}
}

func (p testProvider) ask(_ context.Context, id, _ string) (begun, error) {
	if _, ok := testPeople[id]; !ok {
		return begun{}, errNoSuchPerson
	}
	return p.begin(id), nil
}

func (p testProvider) show(context.Context, string, string) (begun, error) {
	return p.begin("05a5eecd-8b70-480d-9662-b2e63e4bafdb"), nil
}

func (testProvider) link([]byte) (string, error)            { return "https://example.org/scan", nil }
func (testProvider) app([]byte) string                      { return "" }
func (testProvider) returned([]byte, string, string) []byte { return nil }
func (testProvider) back([]byte) bool                       { return false }

func (testProvider) result(_ context.Context, state []byte) (outcome, *evidence, error) {
	var at, id string
	if _, err := fmt.Sscan(string(state), &at, &id); err != nil {
		return expired, nil, err
	}
	if t, err := time.Parse(time.RFC3339Nano, at); err != nil || time.Now().Before(t) {
		return waiting, nil, err
	}
	return approved, &evidence{id: id, attributes: testPeople[id].attributes}, nil
}

func (testProvider) answer(_ context.Context, id, _ string, given challenge) (*evidence, error) {
	who, ok := testPeople[id]
	if !ok || given.AuthFactorType != "PIN" || given.Challenge != "password" {
		return nil, errNotProven
	}
	return &evidence{id: id, attributes: who.attributes}, nil
}
