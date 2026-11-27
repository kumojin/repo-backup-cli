package uc

import (
	"context"
	"errors"
	"testing"

	gh "github.com/google/go-github/v93/github"
	"github.com/kumojin/repo-backup-cli/pkg/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
)

func TestListPrivateReposUseCase_ListsArchivedReposToo(t *testing.T) {
	mockClient := github.NewMockClient(t)

	mockClient.EXPECT().
		ListPrivateRepos(mock.Anything).
		Return(
			[]*gh.Repository{
				{Name: new("repo1"), Archived: new(false), Private: new(true)},
				{Name: new("repo2"), Archived: new(true), Private: new(true)},
			},
			nil,
		)

	repos, err := NewListPrivateReposUseCase(mockClient).Do(context.Background(), "kumojin")

	assert.NoError(t, err)
	assert.Equal(t, []gh.Repository{
		{Name: new("repo1"), Archived: new(false), Private: new(true)},
		{Name: new("repo2"), Archived: new(true), Private: new(true)},
	}, repos)
}

func TestListPrivateReposUseCase_ErrorFromGitHubClient(t *testing.T) {
	// Given
	mockClient := github.NewMockClient(t)

	githubApiError := errors.New("github API error")
	mockClient.EXPECT().
		ListPrivateRepos(mock.Anything).
		Return(nil, githubApiError)

	useCase := NewListPrivateReposUseCase(mockClient)

	// When
	repos, err := useCase.Do(context.Background(), "kumojin")

	// Then
	assert.ErrorIs(t, err, githubApiError)
	assert.Nil(t, repos)
}

func TestListPrivateReposUseCase_NoRepositoriesFoundIsAnError(t *testing.T) {
	mockClient := github.NewMockClient(t)

	mockClient.EXPECT().
		ListPrivateRepos(mock.Anything).
		Return([]*gh.Repository{}, nil)

	repos, err := NewListPrivateReposUseCase(mockClient).Do(context.Background(), "kumojin")

	assert.ErrorIs(t, err, ErrNoPrivateRepository)
	assert.Nil(t, repos)
}
