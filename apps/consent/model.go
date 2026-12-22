package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// The objects are GovStack's (api/consent-openapi.yaml of bb-consent). A field
// marked "ours" is not in that document.

// Policy is the rules of an organisation that agreements refer to.
type Policy struct {
	ID                      string `json:"id,omitempty"`
	Name                    string `json:"name"`
	Version                 string `json:"version"`
	URL                     string `json:"url"`
	Jurisdiction            string `json:"jurisdiction,omitempty"`
	IndustrySector          string `json:"industrySector,omitempty"`
	DataRetentionPeriodDays *int   `json:"dataRetentionPeriodDays,omitempty"`
	GeographicRestriction   string `json:"geographicRestriction,omitempty"`
	StorageLocation         string `json:"storageLocation,omitempty"`
}

func (p *Policy) validate() error {
	switch {
	case strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Version) == "":
		return invalid("a policy needs a name and a version")
	case !webAddress(p.URL):
		return invalid("a policy needs the url where this version of it can be read")
	case p.DataRetentionPeriodDays != nil && *p.DataRetentionPeriodDays < 0:
		return invalid("dataRetentionPeriodDays cannot be negative")
	}
	return nil
}

// Controller is the organisation that answers for the data.
type Controller struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Attribute is one thing about a person that the agreement covers.
type Attribute struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Sensitivity string `json:"sensitivity"`
	Category    string `json:"category"`
}

// Lifecycle is Draft until the agreement may be shown to people.
type Lifecycle struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

var lifecycles = map[string]string{"Draft": "1", "Complete": "2"}

// DataAgreement is one purpose that people are asked to agree to.
type DataAgreement struct {
	ID         string      `json:"id,omitempty"`
	Version    string      `json:"version"`
	Controller *Controller `json:"controller,omitempty"`
	// Policy is as it was in PolicyRevision: a policy that changes later does
	// not change the agreement.
	Policy         *Policy     `json:"policy,omitempty"`
	PolicyRevision string      `json:"policyRevision,omitempty"` // ours
	Purpose        string      `json:"purpose"`
	LawfulBasis    string      `json:"lawfulBasis"`
	DataUse        string      `json:"dataUse,omitempty"`
	DPIA           string      `json:"dpia"`
	Active         bool        `json:"active"`
	Forgettable    bool        `json:"forgettable"`
	Lifecycle      *Lifecycle  `json:"lifecycle,omitempty"`
	DataAttributes []Attribute `json:"dataAttributes,omitempty"` // ours: the schema has no way from an agreement to its attributes
	// NotifyIndividuals is whether the people who agreed are told of a change.
	NotifyIndividuals *bool `json:"notifyIndividuals,omitempty"` // ours

	// Both are unfinished in GovStack's specification and refused here.
	CompatibleWithVersion json.RawMessage `json:"compatibleWithVersion,omitempty"`
	Signature             json.RawMessage `json:"signature,omitempty"`
}

var (
	lawfulBases = []string{"consent", "legal_obligation", "contract", "vital_interest", "public_task", "legitimate_interest"}
	dataUses    = []string{"", "data_source", "data_using_service"}
)

// validate checks the agreement and fills in what was left out.
func (a *DataAgreement) validate() error {
	a.LawfulBasis = strings.ToLower(a.LawfulBasis)
	if a.DataUse == "null" { // so it is written in GovStack's list of values
		a.DataUse = ""
	}
	if len(a.DataAttributes) == 0 {
		a.DataAttributes = nil
	}
	if a.Lifecycle == nil {
		a.Lifecycle = &Lifecycle{Name: "Draft"}
		if a.Active {
			a.Lifecycle.Name = "Complete"
		}
	}
	a.Lifecycle.ID = lifecycles[a.Lifecycle.Name]
	if a.NotifyIndividuals == nil {
		yes := true
		a.NotifyIndividuals = &yes
	}
	for _, unfinished := range []*json.RawMessage{&a.CompatibleWithVersion, &a.Signature} {
		if len(*unfinished) > 0 && string(*unfinished) != "null" {
			return invalid("compatibleWithVersion and signature are not taken: every revision is signed by the block")
		}
		*unfinished = nil
	}
	switch {
	case strings.TrimSpace(a.Version) == "" || strings.TrimSpace(a.Purpose) == "" || strings.TrimSpace(a.DPIA) == "":
		return invalid("an agreement needs a version, a purpose and a dpia")
	case !slices.Contains(lawfulBases, a.LawfulBasis):
		return invalid("lawfulBasis must be one of: " + strings.Join(lawfulBases, ", "))
	case !slices.Contains(dataUses, a.DataUse):
		return invalid("dataUse must be data_source or data_using_service")
	case a.Lifecycle.ID == "":
		return invalid("lifecycle must be Draft or Complete")
	case a.Active && a.Lifecycle.Name != "Complete":
		return invalid("a draft cannot be active")
	}
	if a.Controller != nil {
		if strings.TrimSpace(a.Controller.Name) == "" || !webAddress(a.Controller.URL) {
			return invalid("a controller needs a name and a url")
		}
		if a.Controller.ID == "" {
			a.Controller.ID = "1"
		}
	}
	for i := range a.DataAttributes {
		if strings.TrimSpace(a.DataAttributes[i].Name) == "" {
			return invalid("an attribute needs a name")
		}
		a.DataAttributes[i].ID = strconv.Itoa(i + 1)
	}
	return nil
}

// Individual is a person as this block knows them.
type Individual struct {
	ID                 string `json:"id,omitempty"`
	ExternalID         string `json:"externalId,omitempty"`
	ExternalIDType     string `json:"externalIdType,omitempty"`
	IdentityProviderID string `json:"identityProviderId,omitempty"`
}

// Revision is one state of an object, chained and signed.
type Revision struct {
	ID                     string      `json:"id"`
	SchemaName             string      `json:"schemaName,omitempty"`
	ObjectID               string      `json:"objectId,omitempty"`
	SignedWithoutObjectID  bool        `json:"signedWithoutObjectId"`
	SerializedSnapshot     string      `json:"serializedSnapshot,omitempty"`
	SerializedHash         string      `json:"serializedHash,omitempty"` // SHA-256
	Timestamp              string      `json:"timestamp,omitempty"`
	AuthorizedByIndividual *Individual `json:"authorizedByIndividual,omitempty"`
	AuthorizedByOther      string      `json:"authorizedByOther,omitempty"`
	Successor              *Revision   `json:"successor,omitempty"` // only its id
	PredecessorHash        string      `json:"predecessorHash,omitempty"`
	PredecessorSignature   string      `json:"predecessorSignature,omitempty"`

	// Ours: the place in the chain of all revisions, and the block's signature.
	PreviousChainHash string `json:"previousChainHash,omitempty"`
	ChainHash         string `json:"chainHash,omitempty"`
	Signature         string `json:"signature,omitempty"`
	SigningKey        string `json:"signingKey,omitempty"`
}

// ConsentRecord is one person's answer to one revision of an agreement.
type ConsentRecord struct {
	ID                        string         `json:"id,omitempty"`
	DataAgreement             *DataAgreement `json:"dataAgreement,omitempty"`
	DataAgreementRevision     *Revision      `json:"dataAgreementRevision,omitempty"`
	DataAgreementRevisionHash string         `json:"dataAgreementRevisionHash"`
	Individual                *Individual    `json:"individual,omitempty"`
	OptIn                     *bool          `json:"optIn"`
	State                     string         `json:"state"`
	Signature                 *Signature     `json:"signature,omitempty"`
}

// Webhook is GovStack's form of a subscription.
type Webhook struct {
	ID          string `json:"id,omitempty"`
	PayloadURL  string `json:"payloadUrl"`
	ContentType string `json:"contentType"`
	Disabled    bool   `json:"disabled"`
	SecretKey   string `json:"secretKey"`
}

func webAddress(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// number is an id of the kind that policies, agreements and revisions have.
func number(raw, what string) (int64, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != raw {
		return 0, invalid(what + " is not an id")
	}
	return n, nil
}

// optionalNumber is number, or 0 when there is none.
func optionalNumber(raw, what string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	return number(raw, what)
}

func identifier(raw, what string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return "", invalid(what + " is not an id")
	}
	return id.String(), nil
}

func (r request) number() (int64, error) { return number(chi.URLParam(r.Request, "id"), "the id") }
func (r request) identifier() (string, error) {
	return identifier(chi.URLParam(r.Request, "id"), "the id")
}
func (r request) query(name string) string { return r.URL.Query().Get(name) }

// individual is the person the request is about: a header, so that they are not
// in the logs of what is between here and the caller, or for the two
// operations where GovStack's document says so the query.
func (r request) individual() (string, error) {
	header, query := r.Header.Get(headerIndividual), r.query("individualId")
	if header != "" && query != "" && header != query {
		return "", invalid("the header and the query name different individuals")
	}
	if header == "" {
		header = query
	}
	if header == "" {
		return "", invalid(headerIndividual + " must say which individual this is about")
	}
	return identifier(header, headerIndividual)
}

func userOf(r *http.Request) (string, error) {
	user := strings.TrimSpace(r.Header.Get(headerUser))
	if utf8.RuneCountInString(user) > 200 || !utf8.ValidString(user) || strings.ContainsFunc(user, unicode.IsControl) {
		return "", invalid(headerUser + " has at most 200 characters of text")
	}
	return user, nil
}

// page is the part of a list that was asked for.
func (r request) page() (offset, limit int, err error) {
	limit = 100
	for name, value := range map[string]*int{"offset": &offset, "limit": &limit} {
		if raw := r.query(name); raw != "" {
			if *value, err = strconv.Atoi(raw); err != nil || *value < 0 {
				return 0, 0, invalid(name + " must be a number")
			}
		}
	}
	if limit < 1 || limit > 1000 {
		return 0, 0, invalid("limit is between 1 and 1000")
	}
	return offset, limit, nil
}
