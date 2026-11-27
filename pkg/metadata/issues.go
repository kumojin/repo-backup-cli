package metadata

import (
	"context"
	"fmt"
	"io"
)

var (
	issuesQuery        = mustReadQuery("issues.graphql")
	issueCommentsQuery = mustReadQuery("issue_comments.graphql")
	issueTimelineQuery = mustReadQuery("issue_timeline.graphql")
)

func (e *Exporter) ExportIssues(ctx context.Context, owner string, name string, out io.Writer) ([]string, error) {
	run := e.newRun(
		[]nestedConnection{
			{field: "comments", query: issueCommentsQuery},
			{field: "timelineItems", query: issueTimelineQuery},
		},
		[]string{"labels", "assignees"},
	)

	err := run.writeConnection(ctx, out, run.rootPageFetcher(repositoryRoot(owner, name), connectionPage{query: issuesQuery, field: "issues", pageSize: topLevelPageSize}))
	if err != nil {
		return run.warnings, fmt.Errorf("failed to export the issues of %s/%s: %w", owner, name, err)
	}

	return run.warnings, nil
}
