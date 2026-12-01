package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setGitHubAppEnv(t *testing.T, appID string, keyID string) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)

	viper.Set(githubAppIDKey, appID)
	viper.Set(githubAppKeyIDKey, keyID)
}

func TestGitHubAppConfigWithVersionlessKeyIDTargetsLatestKeyVersion(t *testing.T) {
	setGitHubAppEnv(t, "123456", "https://kv-repo-backup.vault.azure.net/keys/github-app")

	cfg, err := newGitHubAppConfig()

	require.NoError(t, err)
	assert.Equal(t, GitHubAppConfig{
		AppID: 123456,
		Key: KeyVaultKeyID{
			VaultURL: "https://kv-repo-backup.vault.azure.net",
			Name:     "github-app",
			Version:  "",
		},
	}, cfg)
}

func TestGitHubAppConfigAcceptsVersionedKeyID(t *testing.T) {
	setGitHubAppEnv(t, "42", "https://kv-repo-backup.vault.azure.net/keys/github-app/0123abcd")

	cfg, err := newGitHubAppConfig()

	require.NoError(t, err)
	assert.Equal(t, "github-app", cfg.Key.Name)
	assert.Equal(t, "0123abcd", cfg.Key.Version)
}

func TestGitHubAppConfigRejectsInvalidValues(t *testing.T) {
	validKeyID := "https://kv-repo-backup.vault.azure.net/keys/github-app"

	cases := map[string]struct {
		appID string
		keyID string
	}{
		"missing app id":             {appID: "", keyID: validKeyID},
		"non numeric app id":         {appID: "kumojin-repo-backup", keyID: validKeyID},
		"zero app id":                {appID: "0", keyID: validKeyID},
		"missing key id":             {appID: "42", keyID: ""},
		"key id without key":         {appID: "42", keyID: "https://kv-repo-backup.vault.azure.net/keys"},
		"key id not a key":           {appID: "42", keyID: "https://kv-repo-backup.vault.azure.net/secrets/github-app"},
		"key id over plain http":     {appID: "42", keyID: "http://kv-repo-backup.vault.azure.net/keys/github-app"},
		"key id with extra path":     {appID: "42", keyID: "https://kv-repo-backup.vault.azure.net/keys/github-app/v1/extra"},
		"key id outside key vault":   {appID: "42", keyID: "https://attacker.example/keys/github-app"},
		"key id lookalike host":      {appID: "42", keyID: "https://kv.vault.azure.net.attacker.example/keys/github-app"},
		"key id bare suffix":         {appID: "42", keyID: "https://.vault.azure.net/keys/github-app"},
		"key id with credentials":    {appID: "42", keyID: "https://user:pass@kv-repo-backup.vault.azure.net/keys/github-app"},
		"key id with port":           {appID: "42", keyID: "https://kv-repo-backup.vault.azure.net:8443/keys/github-app"},
		"key id with query":          {appID: "42", keyID: "https://kv-repo-backup.vault.azure.net/keys/github-app?x=1"},
		"key id with fragment":       {appID: "42", keyID: "https://kv-repo-backup.vault.azure.net/keys/github-app#x"},
		"key id managed hsm not key": {appID: "42", keyID: "https://kv-repo-backup.managedhsm.azure.net/keys/github-app"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			setGitHubAppEnv(t, tc.appID, tc.keyID)

			_, err := newGitHubAppConfig()

			assert.Error(t, err)
		})
	}
}

func TestConfigIgnoresTheRetiredClassicGitHubToken(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Chdir(t.TempDir())
	envFile := "test.env"
	require.NoError(t, os.WriteFile(filepath.Join(".", envFile), []byte(
		"CLI_GITHUB_TOKEN=ghp_retired\n"+
			"STORAGE_BACKEND=azure\n"+
			"AZURE_STORAGE_ACCOUNT_NAME=account\n"+
			"AZURE_STORAGE_ACCOUNT_URL=https://account.blob.core.windows.net\n"+
			"AZURE_STORAGE_CONTAINER_NAME=backup\n",
	), 0o600))

	_, err := New(envFile)

	assert.ErrorContains(t, err, githubAppIDKey)
}
