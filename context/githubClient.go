package context

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/kumojin/repo-backup-cli/pkg/config"
	"github.com/kumojin/repo-backup-cli/pkg/github"
	"github.com/kumojin/repo-backup-cli/pkg/githubapp"
)

var (
	githubInstallation *githubapp.Installation
)

func GetGitHubInstallation(ctx context.Context, cfg *config.Config) (*githubapp.Installation, error) {
	if githubInstallation != nil {
		return githubInstallation, nil
	}

	credential, err := GetAzureCredential()
	if err != nil {
		return nil, err
	}

	appConfig := cfg.GitHubAppConfig

	keyVaultClient, err := azkeys.NewClient(appConfig.Key.VaultURL, credential, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create Key Vault client: %w", err)
	}

	jwtSigner := githubapp.NewJWTSigner(ctx, githubapp.NewKeyVaultSigner(keyVaultClient, appConfig.Key.Name, appConfig.Key.Version))

	installation, err := githubapp.NewInstallation(ctx, githubapp.InstallationConfig{
		AppID:        appConfig.AppID,
		Organization: cfg.Organization,
		APIBaseURL:   githubapp.DefaultAPIBaseURL,
	}, jwtSigner, http.DefaultTransport)
	if err != nil {
		return nil, err
	}

	githubInstallation = installation

	return githubInstallation, nil
}

func GetGitHubClient(ctx context.Context, cfg *config.Config) (github.Client, error) {
	installation, err := GetGitHubInstallation(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return github.NewClient(installation.Client), nil
}
