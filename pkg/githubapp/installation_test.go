package githubapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fakeAppJWT = "app.jwt.signature"

type fixedJWTSigner struct{}

func (fixedJWTSigner) Sign(jwt.Claims) (string, error) {
	return fakeAppJWT, nil
}

type fakeGitHubAPI struct {
	server              *httptest.Server
	installationLookups []string
	tokenRequests       []string
	installedOrgs       map[string]int64
}

func newFakeGitHubAPI(t *testing.T) *fakeGitHubAPI {
	t.Helper()
	api := &fakeGitHubAPI{installedOrgs: map[string]int64{"kumojin": 99}}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /orgs/{org}/installation", func(w http.ResponseWriter, r *http.Request) {
		api.installationLookups = append(api.installationLookups, r.Header.Get("Authorization"))
		installationID, installed := api.installedOrgs[r.PathValue("org")]
		if !installed {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		writeJSON(w, map[string]any{"id": installationID})
	})
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		api.tokenRequests = append(api.tokenRequests, r.PathValue("id")+" "+r.Header.Get("Authorization"))
		writeJSON(w, map[string]any{"token": "ghs_installation", "expires_at": time.Now().Add(time.Hour).Format(time.RFC3339)})
	})
	mux.HandleFunc("GET /redirect-to", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Query().Get("target"), http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "token ghs_installation", r.Header.Get("Authorization"))
		writeJSON(w, map[string]any{"total_count": 0, "repositories": []any{}})
	})

	api.server = httptest.NewServer(mux)
	t.Cleanup(api.server.Close)

	return api
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func TestInstallationClientResolvesTheOrganizationInstallationWithTheAppJWT(t *testing.T) {
	api := newFakeGitHubAPI(t)

	installation, err := NewInstallation(context.Background(), InstallationConfig{
		AppID:        123456,
		Organization: "kumojin",
		APIBaseURL:   api.server.URL,
	}, fixedJWTSigner{}, http.DefaultTransport)
	require.NoError(t, err)

	_, _, err = installation.Client.Apps.ListRepos(context.Background(), nil)
	require.NoError(t, err)

	assert.Equal(t, []string{"Bearer " + fakeAppJWT}, api.installationLookups)
	assert.Equal(t, []string{"99 Bearer " + fakeAppJWT}, api.tokenRequests)

	token, err := installation.Token(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "ghs_installation", token)
}

func TestInstallationClientFailsExplicitlyWhenTheAppIsNotInstalledOnTheOrganization(t *testing.T) {
	api := newFakeGitHubAPI(t)

	_, err := NewInstallation(context.Background(), InstallationConfig{
		AppID:        123456,
		Organization: "not-kumojin",
		APIBaseURL:   api.server.URL,
	}, fixedJWTSigner{}, http.DefaultTransport)

	assert.ErrorContains(t, err, `not installed on organization "not-kumojin"`)
}

type otherHost struct {
	server                 *httptest.Server
	receivedAuthorizations []string
}

func newOtherHost(t *testing.T) *otherHost {
	t.Helper()
	host := &otherHost{}
	host.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.receivedAuthorizations = append(host.receivedAuthorizations, r.Header.Get("Authorization"))
		writeJSON(w, map[string]any{})
	}))
	t.Cleanup(host.server.Close)
	return host
}

func TestInstallationClientDoesNotFollowARedirectToAnotherHost(t *testing.T) {
	api := newFakeGitHubAPI(t)
	other := newOtherHost(t)
	installation, err := NewInstallation(context.Background(), InstallationConfig{
		AppID: 123456, Organization: "kumojin", APIBaseURL: api.server.URL,
	}, fixedJWTSigner{}, http.DefaultTransport)
	require.NoError(t, err)

	request, err := installation.Client.NewRequest(context.Background(), http.MethodGet, "redirect-to?target="+other.server.URL, nil)
	require.NoError(t, err)
	_, err = installation.Client.Do(request, nil)

	assert.ErrorIs(t, err, ErrRedirectToAnotherHost)
	assert.Empty(t, other.receivedAuthorizations)
}

type failingJWTSigner struct{}

func (failingJWTSigner) Sign(jwt.Claims) (string, error) {
	return "", errors.New("key vault refused to sign")
}

func TestInstallationHTTPClientReportsAnUnavailableTokenAsSuch(t *testing.T) {
	api := newFakeGitHubAPI(t)
	installation, err := NewInstallation(context.Background(), InstallationConfig{
		AppID: 123456, Organization: "kumojin", APIBaseURL: api.server.URL,
	}, fixedJWTSigner{}, http.DefaultTransport)
	require.NoError(t, err)
	installation.transport = ghinstallation.NewFromAppsTransport(mustAppsTransport(t, failingJWTSigner{}, api.server.URL), 99)

	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, api.server.URL+"/graphql", nil)
	require.NoError(t, err)
	_, err = installation.HTTPClient().Do(request)

	assert.ErrorIs(t, err, ErrTokenUnavailable)
}

func mustAppsTransport(t *testing.T, signer ghinstallation.Signer, baseURL string) *ghinstallation.AppsTransport {
	t.Helper()
	appsTransport, err := ghinstallation.NewAppsTransportWithOptions(http.DefaultTransport, 123456, ghinstallation.WithSigner(signer))
	require.NoError(t, err)
	appsTransport.BaseURL = baseURL
	return appsTransport
}

func TestInstallationHTTPClientDoesNotFollowARedirectToAnotherHost(t *testing.T) {
	api := newFakeGitHubAPI(t)
	other := newOtherHost(t)
	installation, err := NewInstallation(context.Background(), InstallationConfig{
		AppID: 123456, Organization: "kumojin", APIBaseURL: api.server.URL,
	}, fixedJWTSigner{}, http.DefaultTransport)
	require.NoError(t, err)

	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, api.server.URL+"/redirect-to?target="+other.server.URL, nil)
	require.NoError(t, err)
	_, err = installation.HTTPClient().Do(request)

	assert.ErrorIs(t, err, ErrRedirectToAnotherHost)
	assert.Empty(t, other.receivedAuthorizations)
}
