package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type settings struct {
	provider provider
	// plainHTTP takes callback addresses without TLS, for tests.
	plainHTTP bool
	keepDays  int
	// identity and messaging are the platform's other blocks. Without the
	// first nobody shows who they are, so there are no certificates to
	// register; without the second nobody is notified.
	identity, messaging neighbour
}

// neighbour is another block, and this one's key there.
type neighbour struct {
	url, key string
	http     *http.Client
}

func (n neighbour) set() bool { return n.url != "" }

func neighbourFromEnv(name string) (neighbour, error) {
	n := neighbour{strings.TrimRight(os.Getenv(name+"_URL"), "/"), os.Getenv(name + "_KEY"), &http.Client{Timeout: 10 * time.Second}}
	if n.url == "" && n.key == "" {
		return n, nil
	}
	u, err := url.Parse(n.url)
	if err != nil || n.key == "" || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !forTests()) {
		return n, fmt.Errorf("%s_URL is the block's https address, and %s_KEY a key of it", name, name)
	}
	return n, nil
}

// forTests reports whether the block may do what is only for tests: serve plain
// HTTP addresses and sign for made-up people. Unset means production.
func forTests() bool {
	e := os.Getenv("ENVIRONMENT")
	return e == "test" || e == "development"
}

func settingsFromEnv() (settings, error) {
	s := settings{plainHTTP: forTests(), keepDays: 30}
	if raw := os.Getenv("ESIGNATURE_KEEP_DAYS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return s, errors.New("ESIGNATURE_KEEP_DAYS is for how many days a signed document can be downloaded")
		}
		s.keepDays = n
	}
	var err error
	if s.identity, err = neighbourFromEnv("IDENTITY"); err != nil {
		return s, err
	}
	if s.messaging, err = neighbourFromEnv("MESSAGING"); err != nil {
		return s, err
	}
	switch name := os.Getenv("ESIGNATURE_PROVIDER"); name {
	case "", "eidmongolia":
		s.provider, err = eidMongoliaFromEnv()
	case "test":
		if !forTests() {
			return s, errors.New("ESIGNATURE_PROVIDER=test is only for ENVIRONMENT=test or development: it signs for anybody")
		}
		s.provider, err = newTestProvider(2 * time.Second)
	default:
		err = fmt.Errorf("ESIGNATURE_PROVIDER %q is not known", name)
	}
	return s, err
}
