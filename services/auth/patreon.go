package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/pkg/errors"
	"github.com/urfave/cli"
)

// PatreonIdentityURL is the Patreon identity endpoint. It is a variable so
// tests in other packages can point it at an httptest server.
var PatreonIdentityURL = "https://www.patreon.com/api/oauth2/v2/identity?fields[user]=email"

// PatreonLinkConfigured reports whether the Patreon OAuth client is set up.
// It gates the link button and routes: without client id and secret there is
// no way to run the flow.
func PatreonLinkConfigured(c *cli.Context) bool {
	return c.String(PatreonClientIDFlag) != "" && c.String(PatreonClientSecretFlag) != ""
}

// FetchPatreonIdentity calls the Patreon identity API with the given access
// token. It requires only the user id: the email may be absent (Apple ID
// users), and sign-in checks it separately, while linking does not need it.
// Failures of the response itself are *PatreonIdentityError, carrying a 1 KB
// body preview for the caller to log; the preview is kept out of Error() so it
// cannot reach an HTTP response. The caller is responsible for logging.
func FetchPatreonIdentity(ctx context.Context, cl *http.Client, accessToken string) (*PatreonUser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, PatreonIdentityURL, nil)
	if err != nil {
		return nil, errors.Wrap(err, "patreon identity: build request failed")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := cl.Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "patreon identity: http call failed")
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, errors.Wrapf(err, "patreon identity: read body failed (status %d)", res.StatusCode)
	}
	preview := string(body)
	if len(preview) > 1024 {
		preview = preview[:1024]
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &PatreonIdentityError{Status: res.StatusCode, Body: preview, Err: errors.Errorf("patreon identity: status %d", res.StatusCode)}
	}
	var data PatreonIdentityResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, &PatreonIdentityError{Status: res.StatusCode, Body: preview, Err: errors.Wrap(err, "patreon identity: unmarshal failed")}
	}
	if data.Data.ID == "" {
		return nil, &PatreonIdentityError{Status: res.StatusCode, Body: preview, Err: errors.New("patreon identity: missing id")}
	}
	return &data.Data, nil
}

// PatreonIdentityResponse represents the complete response from Patreon Identity API
type PatreonIdentityResponse struct {
	Data     PatreonUser           `json:"data"`
	Included []PatreonIncludedItem `json:"included"`
	Links    PatreonResponseLinks  `json:"links"`
}

// PatreonUser represents the main user data from Patreon
type PatreonUser struct {
	ID            string                   `json:"id"`
	Type          string                   `json:"type"`
	Attributes    PatreonUserAttributes    `json:"attributes"`
	Relationships PatreonUserRelationships `json:"relationships"`
}

// PatreonUserAttributes contains user-specific attributes
type PatreonUserAttributes struct {
	Email    string `json:"email"`
	FullName string `json:"full_name"`
}

// PatreonUserRelationships contains related data references
type PatreonUserRelationships struct {
	Campaign PatreonCampaignRelationship `json:"campaign"`
}

// PatreonCampaignRelationship represents the campaign relationship
type PatreonCampaignRelationship struct {
	Data  PatreonRelationshipData  `json:"data"`
	Links PatreonRelationshipLinks `json:"links"`
}

// PatreonRelationshipData represents relationship data reference
type PatreonRelationshipData struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// PatreonRelationshipLinks contains related resource links
type PatreonRelationshipLinks struct {
	Related string `json:"related"`
}

// PatreonIncludedItem represents items in the included array
type PatreonIncludedItem struct {
	ID         string                    `json:"id"`
	Type       string                    `json:"type"`
	Attributes PatreonCampaignAttributes `json:"attributes"`
}

// PatreonCampaignAttributes contains campaign-specific attributes
type PatreonCampaignAttributes struct {
	IsMonthly bool   `json:"is_monthly"`
	Summary   string `json:"summary"`
}

// PatreonResponseLinks contains response-level links
type PatreonResponseLinks struct {
	Self string `json:"self"`
}

// PatreonIdentityError is a failed identity response. Body is a 1 KB preview
// for logs only; Error() deliberately omits it.
type PatreonIdentityError struct {
	Status int
	Body   string
	Err    error
}

func (e *PatreonIdentityError) Error() string { return e.Err.Error() }

func (e *PatreonIdentityError) Unwrap() error { return e.Err }
