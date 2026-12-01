package uc

import (
	"context"
	"errors"
	"fmt"

	gh "github.com/google/go-github/v93/github"
	"github.com/kumojin/repo-backup-cli/pkg/github"
)

var ErrNoPrivateRepository = errors.New("no private repository visible to the GitHub App")

type ListPrivateReposUseCase interface {
	Do(ctx context.Context, organization string) ([]gh.Repository, error)
}

type listPrivateReposUseCase struct {
	githubClient github.Client
}

func NewListPrivateReposUseCase(client github.Client) ListPrivateReposUseCase {
	return &listPrivateReposUseCase{
		githubClient: client,
	}
}

func (uc *listPrivateReposUseCase) Do(ctx context.Context, organization string) ([]gh.Repository, error) {
	repos, err := uc.githubClient.ListPrivateRepos(ctx)
	if err != nil {
		return nil, err
	}

	if len(repos) == 0 {
		return nil, fmt.Errorf("%w in organization %q: check that the GitHub App is installed on all repositories", ErrNoPrivateRepository, organization)
	}

	privateRepos := make([]gh.Repository, len(repos))
	for i, repo := range repos {
		privateRepos[i] = *repo
	}

	return privateRepos, nil
}
