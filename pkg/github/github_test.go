package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	gh "github.com/google/go-github/v93/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type installationRepository struct {
	Name     string `json:"name"`
	Private  bool   `json:"private"`
	Archived bool   `json:"archived"`
}

func newInstallationRepositoriesServer(t *testing.T, pages [][]installationRepository) *gh.Client {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/installation/repositories", r.URL.Path)
		assert.Equal(t, "100", r.URL.Query().Get("per_page"))

		page := 1
		if requested := r.URL.Query().Get("page"); requested != "" {
			_, err := fmt.Sscanf(requested, "%d", &page)
			require.NoError(t, err)
		}

		if page < len(pages) {
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/installation/repositories?per_page=100&page=%d>; rel="next"`, r.Host, page+1))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 0, "repositories": pages[page-1]})
	}))
	t.Cleanup(server.Close)

	baseURL := server.URL + "/"
	client, err := gh.NewClient(gh.WithURLs(&baseURL, nil))
	require.NoError(t, err)

	return client
}

func repositoryNames(repos []*gh.Repository) []string {
	names := make([]string, len(repos))
	for i, repo := range repos {
		names[i] = repo.GetName()
	}
	return names
}

func TestListPrivateReposReturnsEveryPrivateRepositoryOfTheInstallationIncludingArchivedOnes(t *testing.T) {
	client := NewClient(newInstallationRepositoriesServer(t, [][]installationRepository{
		{
			{Name: "api", Private: true},
			{Name: "website", Private: false},
		},
		{
			{Name: "legacy", Private: true, Archived: true},
			{Name: "docs", Private: false, Archived: true},
		},
	}))

	repos, err := client.ListPrivateRepos(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []string{"api", "legacy"}, repositoryNames(repos))
}

func TestListPrivateReposReturnsNothingWhenTheInstallationSeesNoPrivateRepository(t *testing.T) {
	client := NewClient(newInstallationRepositoriesServer(t, [][]installationRepository{
		{{Name: "website", Private: false}},
	}))

	repos, err := client.ListPrivateRepos(context.Background())

	require.NoError(t, err)
	assert.Empty(t, repos)
}
