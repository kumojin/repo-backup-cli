package metadata

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportLabelsWritesEveryLabelOfEveryPage(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		if request.Variables["after"] == nil {
			return `{"data":{"repository":{"labels":{"pageInfo":{"hasNextPage":true,"endCursor":"l1"},"nodes":[{"name":"bug"}]}}}}`
		}
		return `{"data":{"repository":{"labels":{"pageInfo":{"hasNextPage":false,"endCursor":"l2"},"nodes":[{"name":"chore"}]}}}}`
	})
	var out bytes.Buffer

	_, err := NewExporter(client).ExportLabels(context.Background(), "kumojin", "api", &out)

	require.NoError(t, err)
	assert.JSONEq(t, `[{"name":"bug"},{"name":"chore"}]`, out.String())
}

func TestExportBranchProtectionsWarnsWhenAnAllowanceListIsCutOff(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":{"repository":{"branchProtectionRules":{"pageInfo":{"hasNextPage":false,"endCursor":"b1"},"nodes":[
			{"id":"BPR_1","pattern":"main","pushAllowances":{"totalCount":101,"nodes":[]}}
		]}}}}`
	})

	warnings, err := NewExporter(client).ExportBranchProtections(context.Background(), "kumojin", "api", &bytes.Buffer{})

	require.NoError(t, err)
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "pushAllowances cut off at 0 of 101")
}

func TestExportTeamsCompletesTheMembersOfEveryTeam(t *testing.T) {
	api, client := newFakeGraphQLAPI(t, func(request graphQLRequest) string {
		switch {
		case strings.Contains(request.Query, "teams(first: $pageSize"):
			return `{"data":{"organization":{"teams":{"pageInfo":{"hasNextPage":false,"endCursor":"t1"},"nodes":[
				{"id":"T_1","slug":"devs",
				 "members":{"totalCount":2,"pageInfo":{"hasNextPage":true,"endCursor":"m1"},"nodes":[{"role":"MAINTAINER","node":{"login":"alice"}}]},
				 "repositories":{"totalCount":2,"pageInfo":{"hasNextPage":true,"endCursor":"r1"},"nodes":[{"permission":"WRITE","node":{"name":"api"}}]}}
			]}}}}`
		case strings.Contains(request.Query, "repositories(first: $pageSize"):
			assert.Equal(t, "r1", request.Variables["after"])
			return `{"data":{"node":{"repositories":{"pageInfo":{"hasNextPage":false,"endCursor":"r2"},"nodes":[{"permission":"ADMIN","node":{"name":"web"}}]}}}}`
		case strings.Contains(request.Query, "members(first: $pageSize"):
			return `{"data":{"node":{"members":{"pageInfo":{"hasNextPage":false,"endCursor":"m2"},"nodes":[{"role":"MEMBER","node":{"login":"bob"}}]}}}}`
		}
		t.Fatalf("unexpected query: %s", request.Query)
		return ""
	})
	var out bytes.Buffer

	_, err := NewExporter(client).ExportTeams(context.Background(), "kumojin", &out)

	require.NoError(t, err)
	assert.JSONEq(t, `[{"id":"T_1","slug":"devs",
		"members":{"totalCount":2,"nodes":[{"role":"MAINTAINER","node":{"login":"alice"}},{"role":"MEMBER","node":{"login":"bob"}}]},
		"repositories":{"totalCount":2,"nodes":[{"permission":"WRITE","node":{"name":"api"}},{"permission":"ADMIN","node":{"name":"web"}}]}}]`, out.String())
	assert.Equal(t, "kumojin", api.queries[0].Variables["login"])
}

func TestExportTeamsFailsWhenTheOrganizationCannotBeResolved(t *testing.T) {
	_, client := newFakeGraphQLAPI(t, func(graphQLRequest) string {
		return `{"data":{"organization":null},"errors":[{"type":"NOT_FOUND","path":["organization"],"message":"Could not resolve to an Organization"}]}`
	})

	_, err := NewExporter(client).ExportTeams(context.Background(), "kumojin", &bytes.Buffer{})

	assert.ErrorContains(t, err, "Could not resolve to an Organization")
}
