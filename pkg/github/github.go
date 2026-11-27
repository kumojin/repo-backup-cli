package github

import (
	"context"

	gh "github.com/google/go-github/v93/github"
)

const maxPerPage = 100

type Client interface {
	// Repositories
	ListPrivateRepos(ctx context.Context) ([]*gh.Repository, error)
}

type defaultClient struct {
	githubClient *gh.Client
}

func NewClient(gitHubClient *gh.Client) Client {
	return &defaultClient{
		githubClient: gitHubClient,
	}
}

func (c *defaultClient) ListPrivateRepos(ctx context.Context) ([]*gh.Repository, error) {
	opts := &gh.ListOptions{PerPage: maxPerPage, Page: 1}

	var privateRepos []*gh.Repository
	for {
		page, resp, err := c.githubClient.Apps.ListRepos(ctx, opts)
		if err != nil {
			return nil, err
		}

		for _, repo := range page.Repositories {
			if repo.GetPrivate() {
				privateRepos = append(privateRepos, repo)
			}
		}

		if resp.NextPage == 0 {
			return privateRepos, nil
		}

		opts.Page = resp.NextPage
	}
}
