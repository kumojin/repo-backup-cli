package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kumojin/repo-backup-cli/pkg/ghgraphql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type graphQLRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

type fakeGraphQLAPI struct {
	respond func(request graphQLRequest) string
	queries []graphQLRequest
}

func newFakeGraphQLAPI(t *testing.T, respond func(request graphQLRequest) string) (*fakeGraphQLAPI, *ghgraphql.Client) {
	t.Helper()
	api := &fakeGraphQLAPI{respond: respond}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request graphQLRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		api.queries = append(api.queries, request)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(api.respond(request)))
	}))
	t.Cleanup(server.Close)
	return api, ghgraphql.New(server.Client(), ghgraphql.WithEndpoint(server.URL), ghgraphql.WithSleep(func(context.Context, time.Duration) error { return nil }))
}

const githubTimeoutResponse = `{"data":null,"errors":[{"message":"Something went wrong while executing your query. This may be the result of a timeout."}]}`

func requestedPageSize(request graphQLRequest) int {
	return int(request.Variables["pageSize"].(float64))
}

func requestedPageSizes(api *fakeGraphQLAPI, matches func(graphQLRequest) bool) []int {
	sizes := []int{}
	for _, request := range api.queries {
		if matches(request) {
			sizes = append(sizes, requestedPageSize(request))
		}
	}
	return sizes
}

func isIssuesPage(request graphQLRequest) bool {
	return strings.Contains(request.Query, "issues(first: $pageSize")
}

func isIssueCommentsPage(request graphQLRequest) bool {
	return strings.Contains(request.Query, "node(id: $id)") && strings.Contains(request.Query, "comments(first: $pageSize")
}

func TestExportIssuesWritesEveryIssueWithItsCompleteComments(t *testing.T) {
	api, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		switch {
		case isIssuesPage(request) && request.Variables["after"] == nil:
			return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":true,"endCursor":"i1"},"nodes":[
				{"id":"I_1","number":1,"comments":{"totalCount":2,"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[{"body":"first"}]},"timelineItems":{"totalCount":0,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}
			]}}}}`
		case isIssuesPage(request):
			return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":"i2"},"nodes":[
				{"id":"I_2","number":2,"comments":{"totalCount":0,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]},"timelineItems":{"totalCount":1,"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[{"__typename":"LabeledEvent","label":{"name":"bug"}}]}}
			]}}}}`
		case isIssueCommentsPage(request):
			assert.Equal(t, "I_1", request.Variables["id"])
			assert.Equal(t, "c1", request.Variables["after"])
			return `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false,"endCursor":"c2"},"nodes":[{"body":"second"}]}}}}`
		}
		t.Fatalf("unexpected query: %s", request.Query)
		return ""
	})
	var out bytes.Buffer

	warnings, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.JSONEq(t, `[
		{"id":"I_1","number":1,"comments":{"totalCount":2,"nodes":[{"body":"first"},{"body":"second"}]},"timelineItems":{"totalCount":0,"nodes":[]}},
		{"id":"I_2","number":2,"comments":{"totalCount":0,"nodes":[]},"timelineItems":{"totalCount":1,"nodes":[{"__typename":"LabeledEvent","label":{"name":"bug"}}]}}
	]`, out.String())
	assert.Equal(t, "kumojin", api.queries[0].Variables["owner"])
	assert.Equal(t, "api", api.queries[0].Variables["name"])
}

func TestExportIssuesWritesAnEmptyListForARepositoryWithoutIssues(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}`
	})
	var out bytes.Buffer

	_, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.JSONEq(t, `[]`, out.String())
}

func TestExportIssuesKeepsThePartialDataAndReportsTheFailingFields(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":"i1"},"nodes":[
			{"id":"I_1","number":1,"author":null,"comments":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]},"timelineItems":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}
		]}}},"errors":[{"type":"NOT_FOUND","path":["repository","issues","nodes",0,"author"],"message":"Could not resolve to a User"}]}`
	})
	var out bytes.Buffer

	warnings, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "repository.issues.nodes.0.author")
	assert.Contains(t, out.String(), `"number":1`)
}

func TestExportIssuesFailsWhenAPageCannotBeFetched(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":null,"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a Repository"}]}`
	})

	_, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &bytes.Buffer{})

	assert.ErrorContains(t, err, "Could not resolve to a Repository")
}

func TestExportIssuesHalvesThePageSizeWhileGitHubTimesOutThenRestoresIt(t *testing.T) {
	api, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		switch {
		case isIssuesPage(request) && requestedPageSize(request) > 6:
			if request.Variables["after"] == nil {
				return githubTimeoutResponse
			}
			return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":"i2"},"nodes":[{"id":"I_2","number":2}]}}}}`
		case isIssuesPage(request):
			return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":true,"endCursor":"i1"},"nodes":[{"id":"I_1","number":1}]}}}}`
		}
		return `{"data":null}`
	})
	var out bytes.Buffer

	_, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.JSONEq(t, `[{"id":"I_1","number":1},{"id":"I_2","number":2}]`, out.String())
	assert.Equal(t, []int{25, 25, 25, 12, 12, 12, 6, 25}, requestedPageSizes(api, isIssuesPage))
}

func TestExportIssuesHalvesTheFollowUpPageSizeWhileGitHubTimesOut(t *testing.T) {
	api, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		switch {
		case isIssuesPage(request):
			return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":"i1"},"nodes":[
				{"id":"I_1","number":1,"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[{"body":"first"}]}}
			]}}}}`
		case isIssueCommentsPage(request) && requestedPageSize(request) > 25:
			return githubTimeoutResponse
		case isIssueCommentsPage(request):
			return `{"data":{"node":{"comments":{"pageInfo":{"hasNextPage":false,"endCursor":"c2"},"nodes":[{"body":"second"}]}}}}`
		}
		return `{"data":null}`
	})
	var out bytes.Buffer

	_, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), `{"body":"second"}`)
	assert.Equal(t, []int{100, 100, 100, 50, 50, 50, 25}, requestedPageSizes(api, isIssueCommentsPage))
}

func TestExportIssuesGivesUpWhenGitHubTimesOutOnASingleIssue(t *testing.T) {
	api, client := newFakeGraphQLAPI(t, func(graphQLRequest) string { return githubTimeoutResponse })

	_, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &bytes.Buffer{})

	assert.ErrorIs(t, err, ghgraphql.ErrServerSide)
	assert.Equal(t, []int{25, 12, 6, 3, 1}, withoutRepeats(requestedPageSizes(api, isIssuesPage)))
}

func withoutRepeats(sizes []int) []int {
	result := []int{}
	for _, size := range sizes {
		if len(result) == 0 || result[len(result)-1] != size {
			result = append(result, size)
		}
	}
	return result
}

func TestExportIssuesFailsWhenTheRepositoryCannotBeResolved(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository with the name 'kumojin/api'."}]}`
	})

	_, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &bytes.Buffer{})

	assert.ErrorContains(t, err, "Could not resolve to a Repository")
}

func TestExportIssuesFailsWhenAFollowUpPageLosesItsIssue(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		if isIssuesPage(request) {
			return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":"i1"},"nodes":[
				{"id":"I_1","number":1,"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[]},"timelineItems":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}
			]}}}}`
		}
		return `{"data":{"node":null},"errors":[{"type":"NOT_FOUND","path":["node"],"message":"Could not resolve to a node with the global id of 'I_1'"}]}`
	})

	_, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &bytes.Buffer{})

	assert.ErrorContains(t, err, "I_1")
}

func TestExportIssuesWarnsWhenALabelListIsCutOff(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":{"repository":{"issues":{"pageInfo":{"hasNextPage":false,"endCursor":"i1"},"nodes":[
			{"id":"I_1","number":7,"labels":{"totalCount":101,"nodes":[{"name":"bug"}]},"assignees":{"totalCount":0,"nodes":[]},
			 "comments":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]},"timelineItems":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}
		]}}}}`
	})

	warnings, err := NewExporter(client).ExportIssues(context.Background(), "kumojin", "api", &bytes.Buffer{})

	require.NoError(t, err)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "labels")
	assert.Contains(t, warnings[0], "1 of 101")
}
