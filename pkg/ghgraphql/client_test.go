package ghgraphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordedRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

type scriptedResponse struct {
	status  int
	headers map[string]string
	body    string
}

func newScriptedServer(t *testing.T, responses ...scriptedResponse) (*httptest.Server, *[]recordedRequest) {
	t.Helper()
	var requests []recordedRequest
	var calls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		var request recordedRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		requests = append(requests, request)

		response := responses[min(int(calls.Add(1))-1, len(responses)-1)]
		for name, value := range response.headers {
			w.Header().Set(name, value)
		}
		w.WriteHeader(response.status)
		_, _ = w.Write([]byte(response.body))
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

type recordedWaits struct {
	durations []time.Duration
}

func (r *recordedWaits) sleep(ctx context.Context, d time.Duration) error {
	r.durations = append(r.durations, d)
	return ctx.Err()
}

func newTestClient(server *httptest.Server, waits *recordedWaits, now time.Time) *Client {
	return New(server.Client(),
		WithEndpoint(server.URL),
		WithSleep(waits.sleep),
		WithClock(func() time.Time { return now }),
	)
}

type viewerData struct {
	Repository struct {
		Name string `json:"name"`
	} `json:"repository"`
}

func TestQuerySendsTheQueryAndDecodesTheData(t *testing.T) {
	server, requests := newScriptedServer(t, scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`})

	var data viewerData
	err := newTestClient(server, &recordedWaits{}, time.Now()).
		Query(context.Background(), "query($name: String!) { repository(owner: \"kumojin\", name: $name) { name } }", map[string]any{"name": "api"}, &data)

	require.NoError(t, err)
	assert.Equal(t, "api", data.Repository.Name)
	require.Len(t, *requests, 1)
	assert.Equal(t, map[string]any{"name": "api"}, (*requests)[0].Variables)
}

func TestQueryReturnsGraphQLErrorsWithoutRetrying(t *testing.T) {
	server, requests := newScriptedServer(t, scriptedResponse{status: 200, body: `{"data":null,"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a Repository"}]}`})

	err := newTestClient(server, &recordedWaits{}, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorContains(t, err, "Could not resolve to a Repository")
	assert.NotErrorIs(t, err, ErrServerSide)
	assert.Len(t, *requests, 1)
}

func TestQueryRetriesServerErrorsThreeTimes(t *testing.T) {
	server, requests := newScriptedServer(t,
		scriptedResponse{status: 502, body: "bad gateway"},
		scriptedResponse{status: 502, body: "bad gateway"},
		scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`},
	)
	waits := &recordedWaits{}

	var data viewerData
	err := newTestClient(server, waits, time.Now()).Query(context.Background(), "query { x }", nil, &data)

	require.NoError(t, err)
	assert.Equal(t, "api", data.Repository.Name)
	assert.Len(t, *requests, 3)
	assert.Len(t, waits.durations, 2)
}

const githubTransientExecutionError = `{"data":null,"errors":[{"message":"Something went wrong while executing your query on 2026-11-30T13:41:31Z. Please include ` + "`20E9:220CD5`" + ` when reporting this issue."}]}`

func TestQueryRetriesGitHubTransientExecutionErrors(t *testing.T) {
	server, requests := newScriptedServer(t,
		scriptedResponse{status: 200, body: githubTransientExecutionError},
		scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`},
	)
	waits := &recordedWaits{}

	var data viewerData
	err := newTestClient(server, waits, time.Now()).Query(context.Background(), "query { x }", nil, &data)

	require.NoError(t, err)
	assert.Equal(t, "api", data.Repository.Name)
	assert.Len(t, *requests, 2)
	assert.Equal(t, []time.Duration{serverErrorBackoff}, waits.durations)
}

func TestQueryRetriesGitHubTransientExecutionErrorsThatCameWithPartialData(t *testing.T) {
	server, requests := newScriptedServer(t,
		scriptedResponse{status: 200, body: `{"data":{"repository":null},"errors":[{"path":["repository"],"message":"Something went wrong while executing your query. This may be the result of a timeout."}]}`},
		scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`},
	)

	var data viewerData
	err := newTestClient(server, &recordedWaits{}, time.Now()).Query(context.Background(), "query { x }", nil, &data)

	require.NoError(t, err)
	assert.Equal(t, "api", data.Repository.Name)
	assert.Len(t, *requests, 2)
}

func TestQueryGivesUpAfterThreeGitHubTransientExecutionErrors(t *testing.T) {
	server, requests := newScriptedServer(t, scriptedResponse{status: 200, body: githubTransientExecutionError})

	err := newTestClient(server, &recordedWaits{}, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorContains(t, err, "Something went wrong while executing your query")
	assert.ErrorIs(t, err, ErrServerSide)
	assert.Len(t, *requests, 3)
}

func TestQueryGivesUpAfterThreeServerErrors(t *testing.T) {
	server, requests := newScriptedServer(t, scriptedResponse{status: 503, body: "unavailable"})

	err := newTestClient(server, &recordedWaits{}, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorContains(t, err, "503")
	assert.ErrorIs(t, err, ErrServerSide)
	assert.Len(t, *requests, 3)
}

func TestQueryWaitsForRetryAfterOnSecondaryRateLimit(t *testing.T) {
	server, _ := newScriptedServer(t,
		scriptedResponse{status: 403, headers: map[string]string{"Retry-After": "7"}, body: `{"message":"You have exceeded a secondary rate limit"}`},
		scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`},
	)
	waits := &recordedWaits{}

	err := newTestClient(server, waits, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	require.NoError(t, err)
	assert.Equal(t, []time.Duration{7 * time.Second}, waits.durations)
}

func TestQueryWaitsUntilTheRateLimitResetsWhenTheBudgetIsSpent(t *testing.T) {
	now := time.Date(2026, 11, 29, 0, 10, 0, 0, time.UTC)
	reset := now.Add(90 * time.Second)
	server, _ := newScriptedServer(t,
		scriptedResponse{status: 200, headers: map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(reset.Unix(), 10)}, body: `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`},
		scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`},
	)
	waits := &recordedWaits{}

	err := newTestClient(server, waits, now).Query(context.Background(), "query { x }", nil, &viewerData{})

	require.NoError(t, err)
	require.Len(t, waits.durations, 1)
	assert.Equal(t, 90*time.Second+rateLimitResetMargin, waits.durations[0])
}

func TestQueryFailsInsteadOfWaitingTooLongForTheRateLimit(t *testing.T) {
	now := time.Date(2026, 11, 29, 0, 10, 0, 0, time.UTC)
	server, requests := newScriptedServer(t,
		scriptedResponse{status: 403, headers: map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(now.Add(50*time.Minute).Unix(), 10)}, body: `{"message":"API rate limit exceeded"}`},
	)
	waits := &recordedWaits{}

	err := newTestClient(server, waits, now).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorContains(t, err, "rate limit")
	assert.ErrorIs(t, err, ErrRateLimitTooLong)
	assert.NotErrorIs(t, err, ErrServerSide)
	assert.Empty(t, waits.durations)
	assert.Len(t, *requests, 1)
}

func TestQueryKeepsTheDataOfTheRequestThatSpentTheLastPoints(t *testing.T) {
	now := time.Date(2026, 11, 29, 0, 10, 0, 0, time.UTC)
	server, requests := newScriptedServer(t, scriptedResponse{
		status:  200,
		headers: map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(now.Add(50*time.Minute).Unix(), 10)},
		body:    `{"data":{"repository":{"name":"api"}}}`,
	})

	var data viewerData
	err := newTestClient(server, &recordedWaits{}, now).Query(context.Background(), "query { x }", nil, &data)

	require.NoError(t, err)
	assert.Equal(t, "api", data.Repository.Name)
	assert.Len(t, *requests, 1)
}

func TestQueryWaitsAMinuteForARateLimitedErrorWithoutResetHeader(t *testing.T) {
	server, _ := newScriptedServer(t,
		scriptedResponse{status: 200, body: `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`},
		scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`},
	)
	waits := &recordedWaits{}

	err := newTestClient(server, waits, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	require.NoError(t, err)
	assert.Equal(t, []time.Duration{rateLimitFallbackWait}, waits.durations)
}

func TestQueryWaitsAMinuteForASecondaryRateLimitWithoutRetryAfter(t *testing.T) {
	server, _ := newScriptedServer(t,
		scriptedResponse{status: 403, headers: map[string]string{"X-RateLimit-Remaining": "4000"}, body: `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`},
		scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}}}`},
	)
	waits := &recordedWaits{}

	err := newTestClient(server, waits, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	require.NoError(t, err)
	assert.Equal(t, []time.Duration{rateLimitFallbackWait}, waits.durations)
}

func TestQueryDoesNotRetryAForbiddenRequest(t *testing.T) {
	server, requests := newScriptedServer(t, scriptedResponse{status: 403, body: `{"message":"Resource not accessible by integration"}`})

	err := newTestClient(server, &recordedWaits{}, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorContains(t, err, "Resource not accessible by integration")
	assert.Len(t, *requests, 1)
}

func TestQueryReturnsTheDataWithAPartialErrorNamingTheFailingField(t *testing.T) {
	server, requests := newScriptedServer(t, scriptedResponse{status: 200, body: `{"data":{"repository":{"name":"api"}},"errors":[{"type":"NOT_FOUND","path":["repository","issues","nodes",3,"author"],"message":"Could not resolve to a User"}]}`})

	var data viewerData
	err := newTestClient(server, &recordedWaits{}, time.Now()).Query(context.Background(), "query { x }", nil, &data)

	var partial *PartialError
	require.ErrorAs(t, err, &partial)
	assert.ErrorContains(t, err, "repository.issues.nodes.3.author")
	assert.Equal(t, "api", data.Repository.Name)
	assert.Len(t, *requests, 1)
}

func TestQueryTreatsAnAbsurdRetryAfterAsTooLongToWait(t *testing.T) {
	server, requests := newScriptedServer(t, scriptedResponse{status: 429, headers: map[string]string{"Retry-After": "99999999999999"}, body: "slow down"})
	waits := &recordedWaits{}

	err := newTestClient(server, waits, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorContains(t, err, "rate limit")
	assert.ErrorIs(t, err, ErrRateLimitTooLong)
	assert.Empty(t, waits.durations)
	assert.Len(t, *requests, 1)
}

func TestQueryRefusesAResponseBodyLargerThanTheLimit(t *testing.T) {
	oversized := `{"data":{"repository":{"name":"` + strings.Repeat("a", maxResponseBodyBytes) + `"}}}`
	server, _ := newScriptedServer(t, scriptedResponse{status: 200, body: oversized})

	waits := &recordedWaits{}

	err := newTestClient(server, waits, time.Now()).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorContains(t, err, "larger than")
	assert.ErrorIs(t, err, ErrResponseTooLarge)
	assert.NotErrorIs(t, err, ErrServerSide)
	assert.Empty(t, waits.durations)
}

func TestQueryDoesNotRetryARefusedRedirect(t *testing.T) {
	errRedirectRefused := errors.New("redirect refused")
	var redirects atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("the redirect target must not be reached")
	}))
	t.Cleanup(elsewhere.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirects.Add(1)
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)
	httpClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errRedirectRefused }}
	waits := &recordedWaits{}

	err := New(httpClient, WithEndpoint(server.URL), WithSleep(waits.sleep)).Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorIs(t, err, errRedirectRefused)
	assert.NotErrorIs(t, err, ErrServerSide)
	assert.Equal(t, int32(1), redirects.Load())
	assert.Empty(t, waits.durations)
}

type failingTransport struct {
	err   error
	calls *int
}

func (f failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	*f.calls++
	return nil, f.err
}

func TestQueryDoesNotRetryAnErrorDeclaredNonRetryable(t *testing.T) {
	tokenUnavailable := errors.New("installation token unavailable")
	calls := 0
	client := New(&http.Client{Transport: failingTransport{err: fmt.Errorf("signing failed: %w", tokenUnavailable), calls: &calls}},
		WithSleep((&recordedWaits{}).sleep),
		WithNonRetryableErrors(tokenUnavailable),
	)

	err := client.Query(context.Background(), "query { x }", nil, &viewerData{})

	assert.ErrorIs(t, err, tokenUnavailable)
	assert.NotErrorIs(t, err, ErrServerSide)
	assert.Equal(t, 1, calls)
}
