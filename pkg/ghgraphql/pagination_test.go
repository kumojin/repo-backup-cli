package ghgraphql

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pages(t *testing.T, raw ...string) (FetchPage, *[]string) {
	t.Helper()
	var cursors []string
	return func(_ context.Context, after string) (Connection, error) {
		cursors = append(cursors, after)
		var connection Connection
		require.NoError(t, json.Unmarshal([]byte(raw[len(cursors)-1]), &connection))
		return connection, nil
	}, &cursors
}

func TestPaginateVisitsEveryNodeOfEveryPageInOrder(t *testing.T) {
	fetch, cursors := pages(t,
		`{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[{"number":1},{"number":2}]}`,
		`{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"nodes":[{"number":3}]}`,
		`{"pageInfo":{"hasNextPage":false,"endCursor":"c3"},"nodes":[{"number":4}]}`,
	)
	var visited []string

	err := Paginate(context.Background(), fetch, func(node json.RawMessage) error {
		visited = append(visited, string(node))
		return nil
	})

	require.NoError(t, err)
	assert.Equal(t, []string{`{"number":1}`, `{"number":2}`, `{"number":3}`, `{"number":4}`}, visited)
	assert.Equal(t, []string{"", "c1", "c2"}, *cursors)
}

func TestPaginateStopsAtTheFirstFailingPage(t *testing.T) {
	pageFailed := errors.New("GraphQL request failed with HTTP 502")

	err := Paginate(context.Background(), func(context.Context, string) (Connection, error) {
		return Connection{}, pageFailed
	}, func(json.RawMessage) error { return nil })

	assert.ErrorIs(t, err, pageFailed)
}

func TestCompleteConnectionAppendsTheFollowingPagesAndDropsPageInfo(t *testing.T) {
	node := map[string]json.RawMessage{
		"number":   json.RawMessage(`7`),
		"comments": json.RawMessage(`{"totalCount":3,"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[{"body":"a"}]}`),
	}
	fetch, cursors := pages(t,
		`{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"nodes":[{"body":"b"}]}`,
		`{"pageInfo":{"hasNextPage":false,"endCursor":"c3"},"nodes":[{"body":"c"}]}`,
	)

	err := CompleteConnection(context.Background(), node, "comments", fetch)

	require.NoError(t, err)
	assert.JSONEq(t, `{"totalCount":3,"nodes":[{"body":"a"},{"body":"b"},{"body":"c"}]}`, string(node["comments"]))
	assert.Equal(t, []string{"c1", "c2"}, *cursors)
}

func TestCompleteConnectionLeavesACompleteConnectionWithoutPageInfo(t *testing.T) {
	node := map[string]json.RawMessage{
		"comments": json.RawMessage(`{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}`),
	}

	err := CompleteConnection(context.Background(), node, "comments", func(context.Context, string) (Connection, error) {
		t.Fatal("no further page should be fetched")
		return Connection{}, nil
	})

	require.NoError(t, err)
	assert.JSONEq(t, `{"nodes":[]}`, string(node["comments"]))
}

func TestPaginateFailsWhenTheCursorDoesNotAdvance(t *testing.T) {
	err := Paginate(context.Background(), func(context.Context, string) (Connection, error) {
		return Connection{PageInfo: PageInfo{HasNextPage: true, EndCursor: ""}}, nil
	}, func(json.RawMessage) error { return nil })

	assert.ErrorContains(t, err, "cursor")
}

func TestCompleteConnectionFailsWhenTheCursorDoesNotAdvance(t *testing.T) {
	node := map[string]json.RawMessage{
		"comments": json.RawMessage(`{"pageInfo":{"hasNextPage":true,"endCursor":"c1"},"nodes":[]}`),
	}

	err := CompleteConnection(context.Background(), node, "comments", func(context.Context, string) (Connection, error) {
		return Connection{PageInfo: PageInfo{HasNextPage: true, EndCursor: "c1"}}, nil
	})

	assert.ErrorContains(t, err, "cursor")
}

type sizedFetchRecorder struct {
	sizes  []int
	failAt func(pageSize int) error
}

func (r *sizedFetchRecorder) fetch(_ context.Context, _ string, pageSize int) (Connection, error) {
	r.sizes = append(r.sizes, pageSize)
	if err := r.failAt(pageSize); err != nil {
		return Connection{}, err
	}
	return Connection{Nodes: []json.RawMessage{json.RawMessage(`{}`)}}, nil
}

func TestHalvingPageSizeRetriesTheSamePageWithHalfAsManyNodesAfterAServerSideError(t *testing.T) {
	recorder := &sizedFetchRecorder{failAt: func(pageSize int) error {
		if pageSize > 6 {
			return ErrServerSide
		}
		return nil
	}}
	fetch := HalvingPageSizeOnServerSideErrors(25, recorder.fetch)

	_, err := fetch(context.Background(), "c1")
	require.NoError(t, err)
	_, err = fetch(context.Background(), "c2")
	require.NoError(t, err)

	assert.Equal(t, []int{25, 12, 6, 25, 12, 6}, recorder.sizes)
}

func TestHalvingPageSizeRetriesTheSamePageWithHalfAsManyNodesWhenTheResponseIsTooLarge(t *testing.T) {
	recorder := &sizedFetchRecorder{failAt: func(pageSize int) error {
		if pageSize > 12 {
			return ErrResponseTooLarge
		}
		return nil
	}}

	_, err := HalvingPageSizeOnServerSideErrors(25, recorder.fetch)(context.Background(), "")

	require.NoError(t, err)
	assert.Equal(t, []int{25, 12}, recorder.sizes)
}

func TestHalvingPageSizeGivesUpAfterASinglePageFails(t *testing.T) {
	recorder := &sizedFetchRecorder{failAt: func(int) error { return ErrServerSide }}

	_, err := HalvingPageSizeOnServerSideErrors(25, recorder.fetch)(context.Background(), "")

	assert.ErrorIs(t, err, ErrServerSide)
	assert.Equal(t, []int{25, 12, 6, 3, 1}, recorder.sizes)
}

func TestHalvingPageSizeDoesNotRetryOtherErrors(t *testing.T) {
	notFound := errors.New("Could not resolve to a Repository")
	recorder := &sizedFetchRecorder{failAt: func(int) error { return notFound }}

	_, err := HalvingPageSizeOnServerSideErrors(25, recorder.fetch)(context.Background(), "")

	assert.ErrorIs(t, err, notFound)
	assert.Equal(t, []int{25}, recorder.sizes)
}
