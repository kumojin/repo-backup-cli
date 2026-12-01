package githubapp

import (
	"context"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
)

type KeyVaultSigner struct {
	client     *azkeys.Client
	keyName    string
	keyVersion string
}

func NewKeyVaultSigner(client *azkeys.Client, keyName string, keyVersion string) *KeyVaultSigner {
	return &KeyVaultSigner{client: client, keyName: keyName, keyVersion: keyVersion}
}

func (s *KeyVaultSigner) SignSHA256Digest(ctx context.Context, digest []byte) ([]byte, error) {
	algorithm := azkeys.SignatureAlgorithmRS256

	response, err := s.client.Sign(ctx, s.keyName, s.keyVersion, azkeys.SignParameters{
		Algorithm: &algorithm,
		Value:     digest,
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("key vault refused to sign with key %q: %w", s.keyName, err)
	}

	return response.Result, nil
}
