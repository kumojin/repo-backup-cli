package metadata

import (
	"context"
	"fmt"
	"io"
)

const (
	pullsNestedPageSize         = 5
	pullsThreadCommentsPageSize = 5
	pullsReactorsPageSize       = 10
	pullsTimelinePageSize       = 100
	reviewThreadsFollowUpSize   = 20
)

var (
	pullsQuery                = mustReadQuery("pulls.graphql")
	pullCommentsQuery         = mustReadQuery("pull_comments.graphql")
	pullReviewsQuery          = mustReadQuery("pull_reviews.graphql")
	pullReviewThreadsQuery    = mustReadQuery("pull_review_threads.graphql")
	pullTimelineQuery         = mustReadQuery("pull_timeline.graphql")
	reviewThreadCommentsQuery = mustReadQuery("review_thread_comments.graphql")
)

func (e *Exporter) ExportPulls(ctx context.Context, owner string, name string, out io.Writer) ([]string, error) {
	reactors := map[string]any{"reactorsPageSize": pullsReactorsPageSize}

	run := e.newRun(
		[]nestedConnection{
			{field: "comments", query: pullCommentsQuery, variables: reactors},
			{field: "reviews", query: pullReviewsQuery, variables: reactors},
			{
				field:     "reviewThreads",
				query:     pullReviewThreadsQuery,
				pageSize:  reviewThreadsFollowUpSize,
				variables: map[string]any{"reactorsPageSize": pullsReactorsPageSize, "threadCommentsPageSize": pullsThreadCommentsPageSize},
				children:  []nestedConnection{{field: "comments", query: reviewThreadCommentsQuery, variables: reactors}},
			},
			{field: "timelineItems", query: pullTimelineQuery},
		},
		[]string{"labels", "assignees"},
	)

	err := run.writeConnection(ctx, out, run.rootPageFetcher(repositoryRoot(owner, name), connectionPage{
		query:    pullsQuery,
		field:    "pullRequests",
		pageSize: topLevelPageSize,
		variables: map[string]any{
			"nestedPageSize":         pullsNestedPageSize,
			"threadCommentsPageSize": pullsThreadCommentsPageSize,
			"reactorsPageSize":       pullsReactorsPageSize,
			"timelinePageSize":       pullsTimelinePageSize,
		},
	}))
	if err != nil {
		return run.warnings, fmt.Errorf("failed to export the pull requests of %s/%s: %w", owner, name, err)
	}

	return run.warnings, nil
}
