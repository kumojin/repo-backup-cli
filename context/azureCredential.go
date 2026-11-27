package context

import (
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
)

var (
	azureCredential *azidentity.DefaultAzureCredential
)

func GetAzureCredential() (*azidentity.DefaultAzureCredential, error) {
	if azureCredential == nil {
		credential, err := azidentity.NewDefaultAzureCredential(nil)
		if err != nil {
			return nil, fmt.Errorf("failed to create Azure DefaultAzureCredential: %w", err)
		}
		azureCredential = credential
	}

	return azureCredential, nil
}
