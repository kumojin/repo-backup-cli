package metadata

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func isPullsPage(request graphQLRequest) bool {
	return strings.Contains(request.Query, "pullRequests(first: $pageSize")
}

func isThreadCommentsPage(request graphQLRequest) bool {
	return strings.Contains(request.Query, "... on PullRequestReviewThread")
}

const emptyConnection = `{"totalCount":0,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}`

func TestExportPullsCompletesTheCommentsOfEveryReviewThread(t *testing.T) {
	api, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		switch {
		case isPullsPage(request):
			return `{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":false,"endCursor":"p1"},"nodes":[
				{"id":"PR_1","number":12,"comments":` + emptyConnection + `,"reviews":` + emptyConnection + `,"timelineItems":` + emptyConnection + `,
				 "reviewThreads":{"totalCount":1,"pageInfo":{"hasNextPage":false,"endCursor":"t1"},"nodes":[
					{"id":"RT_1","path":"main.go","comments":{"totalCount":2,"pageInfo":{"hasNextPage":true,"endCursor":"rc1"},"nodes":[{"body":"nit"}]}}
				 ]}}
			]}}}}`
		case isThreadCommentsPage(request):
			assert.Equal(t, "RT_1", request.Variables["id"])
			assert.Equal(t, "rc1", request.Variables["after"])
			return `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false,"endCursor":"rc2"},"nodes":[{"body":"fixed"}]}}}}`
		}
		t.Fatalf("unexpected query: %s", request.Query)
		return ""
	})
	var out bytes.Buffer

	warnings, err := NewExporter(client).ExportPulls(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.JSONEq(t, `[{"id":"PR_1","number":12,
		"comments":{"totalCount":0,"nodes":[]},"reviews":{"totalCount":0,"nodes":[]},"timelineItems":{"totalCount":0,"nodes":[]},
		"reviewThreads":{"totalCount":1,"nodes":[{"id":"RT_1","path":"main.go","comments":{"totalCount":2,"nodes":[{"body":"nit"},{"body":"fixed"}]}}]}}]`, out.String())
	assert.EqualValues(t, 10, api.queries[0].Variables["reactorsPageSize"])
	assert.EqualValues(t, 5, api.queries[0].Variables["nestedPageSize"])
}

func TestExportPullsCompletesTheThreadsFetchedOnAFollowUpPage(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		switch {
		case isPullsPage(request):
			return `{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":false,"endCursor":"p1"},"nodes":[
				{"id":"PR_1","number":12,"comments":` + emptyConnection + `,"reviews":` + emptyConnection + `,"timelineItems":` + emptyConnection + `,
				 "reviewThreads":{"totalCount":1,"pageInfo":{"hasNextPage":true,"endCursor":"t0"},"nodes":[]}}
			]}}}}`
		case isThreadCommentsPage(request):
			return `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false,"endCursor":"rc2"},"nodes":[{"body":"second"}]}}}}`
		case strings.Contains(request.Query, "reviewThreads(first: $pageSize"):
			return `{"data":{"node":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":"t1"},"nodes":[
				{"id":"RT_9","comments":{"totalCount":2,"pageInfo":{"hasNextPage":true,"endCursor":"rc1"},"nodes":[{"body":"first"}]}}
			]}}}}`
		}
		t.Fatalf("unexpected query: %s", request.Query)
		return ""
	})
	var out bytes.Buffer

	_, err := NewExporter(client).ExportPulls(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), `"nodes":[{"body":"first"},{"body":"second"}]`)
}

func TestExportPullsKeepsAPullRequestWhoseReviewThreadsCouldNotBeResolved(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":false,"endCursor":"p1"},"nodes":[
			{"id":"PR_1","number":12,"comments":` + emptyConnection + `,"reviews":` + emptyConnection + `,"timelineItems":` + emptyConnection + `,"reviewThreads":null}
		]}}},"errors":[{"type":"FORBIDDEN","path":["repository","pullRequests","nodes",0,"reviewThreads"],"message":"Resource not accessible"}]}`
	})
	var out bytes.Buffer

	warnings, err := NewExporter(client).ExportPulls(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.Len(t, warnings, 1)
	assert.Contains(t, out.String(), `"reviewThreads":null`)
}

func TestExportPullsFetchesFollowUpReviewThreadsInSmallPages(t *testing.T) {
	api, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		if isPullsPage(request) {
			return `{"data":{"repository":{"pullRequests":{"pageInfo":{"hasNextPage":false,"endCursor":"p1"},"nodes":[
				{"id":"PR_1","number":12,"comments":` + emptyConnection + `,"reviews":` + emptyConnection + `,"timelineItems":` + emptyConnection + `,
				 "reviewThreads":{"totalCount":6,"pageInfo":{"hasNextPage":true,"endCursor":"t5"},"nodes":[]}}
			]}}}}`
		}
		return `{"data":{"node":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":"t6"},"nodes":[]}}}}`
	})

	_, err := NewExporter(client).ExportPulls(context.Background(), "kumojin", "api", &bytes.Buffer{})

	require.NoError(t, err)
	require.Len(t, api.queries, 2)
	assert.EqualValues(t, 20, api.queries[1].Variables["pageSize"])
}
