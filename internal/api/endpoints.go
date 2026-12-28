// Package api is the CLI's only network code: the device-code login,
// token storage, and the calls `link` and `status --push` make. Nothing
// here runs unless the developer has run `appstorys-cli link`.
package api

import (
	"errors"
	"strings"

	"golang.org/x/oauth2"
)

// Default endpoints: production. Config (api.url, api.auth_url,
// api.client_id) or APPSTORYS_CLI_API_URL / APPSTORYS_CLI_AUTH_URL /
// APPSTORYS_CLI_CLIENT_ID override them. There is no staging auth host, and
// tokens are validated by the service that issued them, so the device flow
// only works against production. Vars so tests can clear them.
var (
	DefaultAPIURL   = "https://backend.appstorys.com"
	DefaultAuthURL  = "https://auth.appstorys.com"
	DefaultClientID = "appstorys-cli"
)

// Every path the CLI calls, in one place so the contract is easy to
// check against the backend.
const (
	pathDeviceAuthorization = "/o/device-authorization/" // django-oauth-toolkit, RFC 8628
	pathToken               = "/o/token/"
	pathWhoAmI              = "/api/v1/cli/whoami/"
	pathIntegrationReports  = "/api/v1/cli/integration-reports/"
	pathAPIKeys             = "/api/v1/cli/api-keys/"
)

// Scope is the OAuth scope the CLI token carries.
const Scope = "cli"

// Endpoints says where the backend is.
type Endpoints struct {
	APIURL   string // asb, e.g. https://backend.appstorys.com
	AuthURL  string // the OAuth host
	ClientID string // the CLI's public OAuth client
}

// ErrNotConfigured means the backend location isn't known yet.
var ErrNotConfigured = errors.New("the AppStorys API location isn't configured: set api.url, api.auth_url and api.client_id in .appstorys-cli.yaml (or APPSTORYS_CLI_API_URL, APPSTORYS_CLI_AUTH_URL, APPSTORYS_CLI_CLIENT_ID)")

// Resolve fills empty fields from the defaults and checks nothing is
// missing.
func (e Endpoints) Resolve() (Endpoints, error) {
	if e.APIURL == "" {
		e.APIURL = DefaultAPIURL
	}
	if e.AuthURL == "" {
		e.AuthURL = DefaultAuthURL
	}
	if e.ClientID == "" {
		e.ClientID = DefaultClientID
	}
	e.APIURL = strings.TrimRight(e.APIURL, "/")
	e.AuthURL = strings.TrimRight(e.AuthURL, "/")
	if e.APIURL == "" || e.AuthURL == "" || e.ClientID == "" {
		return e, ErrNotConfigured
	}
	return e, nil
}

func (e Endpoints) oauth() *oauth2.Config {
	return &oauth2.Config{
		ClientID: e.ClientID,
		Scopes:   []string{Scope},
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: e.AuthURL + pathDeviceAuthorization,
			TokenURL:      e.AuthURL + pathToken,
			AuthStyle:     oauth2.AuthStyleInParams, // public client: no secret
		},
	}
}
