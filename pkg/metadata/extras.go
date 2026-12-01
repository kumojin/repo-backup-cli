package metadata

import (
	"context"
	"fmt"
	"io"
)

const repositoryExtrasPageSize = 100

var (
	labelsQuery            = mustReadQuery("labels.graphql")
	milestonesQuery        = mustReadQuery("milestones.graphql")
	commitCommentsQuery    = mustReadQuery("commit_comments.graphql")
	branchProtectionsQuery = mustReadQuery("branch_protections.graphql")
	teamsQuery             = mustReadQuery("teams.graphql")
	teamMembersQuery       = mustReadQuery("team_members.graphql")
	teamRepositoriesQuery  = mustReadQuery("team_repositories.graphql")
)

var branchProtectionCappedLists = []string{
	"pushAllowances",
	"reviewDismissalAllowances",
	"bypassPullRequestAllowances",
	"bypassForcePushAllowances",
}

func (e *Exporter) ExportLabels(ctx context.Context, owner string, name string, out io.Writer) ([]string, error) {
	return e.exportRepositoryConnection(ctx, labelsQuery, "labels", owner, name, out, nil)
}

func (e *Exporter) ExportMilestones(ctx context.Context, owner string, name string, out io.Writer) ([]string, error) {
	return e.exportRepositoryConnection(ctx, milestonesQuery, "milestones", owner, name, out, nil)
}

func (e *Exporter) ExportCommitComments(ctx context.Context, owner string, name string, out io.Writer) ([]string, error) {
	return e.exportRepositoryConnection(ctx, commitCommentsQuery, "commitComments", owner, name, out, nil)
}

func (e *Exporter) ExportBranchProtections(ctx context.Context, owner string, name string, out io.Writer) ([]string, error) {
	return e.exportRepositoryConnection(ctx, branchProtectionsQuery, "branchProtectionRules", owner, name, out, branchProtectionCappedLists)
}

func (e *Exporter) exportRepositoryConnection(ctx context.Context, query string, field string, owner string, name string, out io.Writer, cappedLists []string) ([]string, error) {
	run := e.newRun(nil, cappedLists)

	err := run.writeConnection(ctx, out, run.rootPageFetcher(repositoryRoot(owner, name), connectionPage{query: query, field: field, pageSize: repositoryExtrasPageSize}))
	if err != nil {
		return run.warnings, fmt.Errorf("failed to export the %s of %s/%s: %w", field, owner, name, err)
	}

	return run.warnings, nil
}

func (e *Exporter) ExportTeams(ctx context.Context, organization string, out io.Writer) ([]string, error) {
	run := e.newRun(
		[]nestedConnection{
			{field: "members", query: teamMembersQuery},
			{field: "repositories", query: teamRepositoriesQuery},
		},
		nil,
	)

	fetch := run.rootPageFetcher(organizationRoot(organization), connectionPage{query: teamsQuery, field: "teams", pageSize: topLevelPageSize})
	if err := run.writeConnection(ctx, out, fetch); err != nil {
		return run.warnings, fmt.Errorf("failed to export the teams of %s: %w", organization, err)
	}

	return run.warnings, nil
}
