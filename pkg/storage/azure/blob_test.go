package azure

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/kumojin/repo-backup-cli/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUploadNeverReplacesAnExistingBlob(t *testing.T) {
	var commitConditions []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("comp") != "block" {
			commitConditions = append(commitConditions, r.Header.Get("If-None-Match"))
		}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(server.Close)
	client, err := azblob.NewClientWithNoCredential(server.URL, nil)
	require.NoError(t, err)
	cfg := &config.Config{AzureStorageConfig: config.AzureStorageConfig{AccountUrl: server.URL, ContainerName: "backup"}}

	_, err = NewBlobRepository(cfg, client).Upload(context.Background(), "2026-11-30T000012Z-kumojin-backup.tar.gz", strings.NewReader("archive"))

	require.NoError(t, err)
	assert.Equal(t, []string{"*"}, commitConditions)
}
