package config

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/viper"
)

const (
	keyVaultKeysCollection = "keys"
	keyVaultHostSuffix     = ".vault.azure.net"
)

type KeyVaultKeyID struct {
	VaultURL string
	Name     string
	Version  string
}

type GitHubAppConfig struct {
	AppID int64
	Key   KeyVaultKeyID
}

func newGitHubAppConfig() (GitHubAppConfig, error) {
	appID, err := parseGitHubAppID(viper.GetString(githubAppIDKey))
	if err != nil {
		return GitHubAppConfig{}, err
	}

	key, err := parseKeyVaultKeyID(viper.GetString(githubAppKeyIDKey))
	if err != nil {
		return GitHubAppConfig{}, err
	}

	return GitHubAppConfig{AppID: appID, Key: key}, nil
}

func parseGitHubAppID(raw string) (int64, error) {
	if raw == "" {
		return 0, fmt.Errorf("%s is not set", githubAppIDKey)
	}

	appID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || appID <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", githubAppIDKey, raw)
	}

	return appID, nil
}

func parseKeyVaultKeyID(raw string) (KeyVaultKeyID, error) {
	if raw == "" {
		return KeyVaultKeyID{}, fmt.Errorf("%s is not set", githubAppKeyIDKey)
	}

	keyURL, err := url.Parse(raw)
	if err != nil || !isKeyVaultURL(keyURL) {
		return KeyVaultKeyID{}, invalidKeyVaultKeyID(raw)
	}

	segments := strings.Split(strings.Trim(keyURL.Path, "/"), "/")
	if len(segments) < 2 || len(segments) > 3 || segments[0] != keyVaultKeysCollection || segments[1] == "" {
		return KeyVaultKeyID{}, invalidKeyVaultKeyID(raw)
	}

	key := KeyVaultKeyID{VaultURL: "https://" + keyURL.Host, Name: segments[1]}
	if len(segments) == 3 {
		key.Version = segments[2]
	}

	return key, nil
}

func isKeyVaultURL(keyURL *url.URL) bool {
	return keyURL.Scheme == "https" &&
		keyURL.User == nil &&
		keyURL.Port() == "" &&
		keyURL.RawQuery == "" &&
		keyURL.Fragment == "" &&
		strings.HasSuffix(keyURL.Hostname(), keyVaultHostSuffix) &&
		len(keyURL.Hostname()) > len(keyVaultHostSuffix)
}

func invalidKeyVaultKeyID(raw string) error {
	return fmt.Errorf("%s must look like https://<vault>%s/keys/<name>[/<version>], got %q", githubAppKeyIDKey, keyVaultHostSuffix, raw)
}
