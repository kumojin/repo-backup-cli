package githubapp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticTokenCredential struct{}

func (staticTokenCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "managed-identity-token", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

type signRequest struct {
	Algorithm string `json:"alg"`
	Value     string `json:"value"`
}

type recordedSignCall struct {
	path    string
	request signRequest
}

func newFakeKeyVault(t *testing.T, signature []byte) (*httptest.Server, *[]recordedSignCall) {
	t.Helper()
	var calls []recordedSignCall

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Bearer authorization="https://login.microsoftonline.com/tenant", resource="https://vault.azure.net"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		var body signRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		calls = append(calls, recordedSignCall{path: r.URL.Path, request: body})

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"kid":   "https://kv-repo-backup.vault.azure.net/keys/github-app/0123abcd",
			"value": base64.RawURLEncoding.EncodeToString(signature),
		})
	}))
	t.Cleanup(server.Close)

	return server, &calls
}

func newFakeKeyVaultClient(t *testing.T, server *httptest.Server) *azkeys.Client {
	t.Helper()
	client, err := azkeys.NewClient(server.URL, staticTokenCredential{}, &azkeys.ClientOptions{
		ClientOptions:                        azcore.ClientOptions{Transport: server.Client()},
		DisableChallengeResourceVerification: true,
	})
	require.NoError(t, err)

	return client
}

func TestKeyVaultSignerSignsTheDigestWithRS256OnTheConfiguredKey(t *testing.T) {
	expectedSignature := []byte("signature-from-key-vault")
	server, calls := newFakeKeyVault(t, expectedSignature)
	digest := sha256.Sum256([]byte("header.payload"))

	signature, err := NewKeyVaultSigner(newFakeKeyVaultClient(t, server), "github-app", "0123abcd").
		SignSHA256Digest(context.Background(), digest[:])

	require.NoError(t, err)
	assert.Equal(t, expectedSignature, signature)
	require.Len(t, *calls, 1)
	assert.Equal(t, "/keys/github-app/0123abcd/sign", (*calls)[0].path)
	assert.Equal(t, "RS256", (*calls)[0].request.Algorithm)
	assert.Equal(t, base64.RawURLEncoding.EncodeToString(digest[:]), (*calls)[0].request.Value)
}

func TestKeyVaultSignerWithoutVersionSignsWithTheLatestKeyVersion(t *testing.T) {
	server, calls := newFakeKeyVault(t, []byte("signature"))
	digest := sha256.Sum256([]byte("header.payload"))

	_, err := NewKeyVaultSigner(newFakeKeyVaultClient(t, server), "github-app", "").
		SignSHA256Digest(context.Background(), digest[:])

	require.NoError(t, err)
	require.Len(t, *calls, 1)
	assert.True(t, strings.HasPrefix((*calls)[0].path, "/keys/github-app/"))
	assert.NotContains(t, strings.TrimPrefix((*calls)[0].path, "/keys/github-app/"), "0123abcd")
}
