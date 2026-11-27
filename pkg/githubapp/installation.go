package githubapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v93/github"
)

const (
	DefaultAPIBaseURL = "https://api.github.com"
	apiRequestTimeout = time.Minute
)

const maxRedirects = 10

var (
	ErrTokenUnavailable      = errors.New("GitHub App installation token unavailable")
	ErrRedirectToAnotherHost = errors.New("GitHub redirected to another host, which would receive the installation token")
)

type InstallationConfig struct {
	AppID        int64
	Organization string
	APIBaseURL   string
}

type Installation struct {
	Client    *gh.Client
	transport *ghinstallation.Transport
}

func NewInstallation(ctx context.Context, cfg InstallationConfig, signer ghinstallation.Signer, base http.RoundTripper) (*Installation, error) {
	apiBaseURL := strings.TrimRight(cfg.APIBaseURL, "/")

	appTransport, err := ghinstallation.NewAppsTransportWithOptions(base, cfg.AppID, ghinstallation.WithSigner(signer))
	if err != nil {
		return nil, fmt.Errorf("failed to create GitHub App transport: %w", err)
	}
	appTransport.BaseURL = apiBaseURL

	appClient, err := newGitHubClient(appTransport, apiBaseURL)
	if err != nil {
		return nil, err
	}

	installation, _, err := appClient.Apps.GetOrganizationInstallation(ctx, cfg.Organization)
	if err != nil {
		var responseErr *gh.ErrorResponse
		if errors.As(err, &responseErr) && responseErr.Response.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("GitHub App %d is not installed on organization %q", cfg.AppID, cfg.Organization)
		}
		return nil, fmt.Errorf("failed to find the GitHub App installation on organization %q: %w", cfg.Organization, err)
	}

	installationTransport := ghinstallation.NewFromAppsTransport(appTransport, installation.GetID())

	installationClient, err := newGitHubClient(installationTransport, apiBaseURL)
	if err != nil {
		return nil, err
	}

	return &Installation{Client: installationClient, transport: installationTransport}, nil
}

func (i *Installation) Token(ctx context.Context) (string, error) {
	token, err := i.transport.Token(ctx)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrTokenUnavailable, err)
	}
	return token, nil
}

func (i *Installation) HTTPClient() *http.Client {
	return &http.Client{Transport: tokenCheckingTransport{installation: i}, Timeout: apiRequestTimeout, CheckRedirect: refuseRedirectsToAnotherHost}
}

type tokenCheckingTransport struct {
	installation *Installation
}

func (t tokenCheckingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if _, err := t.installation.Token(request.Context()); err != nil {
		if request.Body != nil {
			_ = request.Body.Close()
		}
		return nil, err
	}
	return t.installation.transport.RoundTrip(request)
}

func newGitHubClient(transport http.RoundTripper, apiBaseURL string) (*gh.Client, error) {
	baseURL := apiBaseURL + "/"

	httpClient := &http.Client{Transport: transport, CheckRedirect: refuseRedirectsToAnotherHost}
	client, err := gh.NewClient(gh.WithHTTPClient(httpClient), gh.WithURLs(&baseURL, nil))
	if err != nil {
		return nil, fmt.Errorf("failed to create GitHub client: %w", err)
	}

	return client, nil
}

func refuseRedirectsToAnotherHost(request *http.Request, via []*http.Request) error {
	original := via[0].URL
	if request.URL.Scheme != original.Scheme || request.URL.Host != original.Host {
		return fmt.Errorf("%w: %s", ErrRedirectToAnotherHost, request.URL.Host)
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	return nil
}
