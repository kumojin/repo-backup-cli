package ghgraphql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultEndpoint             = "https://api.github.com/graphql"
	attempts                    = 3
	maxRateLimitWait            = 15 * time.Minute
	rateLimitResetMargin        = 5 * time.Second
	rateLimitFallbackWait       = time.Minute
	serverErrorBackoff          = 2 * time.Second
	maxErrorBodyBytes           = 1024
	maxResponseBodyBytes        = 32 << 20
	rateLimitedErrorType        = "RATE_LIMITED"
	secondaryRateLimitPhrase    = "secondary rate limit"
	githubTransientErrorPhrase  = "Something went wrong while executing your query"
	rateLimitRemainingHeader    = "X-RateLimit-Remaining"
	rateLimitResetHeader        = "X-RateLimit-Reset"
	retryAfterHeader            = "Retry-After"
	exhaustedRateLimitRemaining = "0"
)

var (
	ErrServerSide       = errors.New("GitHub failed to execute the query on its side")
	ErrRateLimitTooLong = errors.New("GitHub rate limit resets later than the backup can wait")
	ErrResponseTooLarge = errors.New("GraphQL response is too large")
)

type SleepFunc func(ctx context.Context, d time.Duration) error

type Client struct {
	httpClient         *http.Client
	endpoint           string
	sleep              SleepFunc
	now                func() time.Time
	nonRetryableErrors []error
}

type Option func(*Client)

func WithEndpoint(endpoint string) Option {
	return func(c *Client) { c.endpoint = endpoint }
}

func WithSleep(sleep SleepFunc) Option {
	return func(c *Client) { c.sleep = sleep }
}

func WithNonRetryableErrors(errs ...error) Option {
	return func(c *Client) { c.nonRetryableErrors = append(c.nonRetryableErrors, errs...) }
}

func WithClock(now func() time.Time) Option {
	return func(c *Client) { c.now = now }
}

func New(httpClient *http.Client, opts ...Option) *Client {
	c := &Client{httpClient: httpClient, endpoint: DefaultEndpoint, sleep: sleepContext, now: time.Now}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

type GraphQLError struct {
	Type    string `json:"type"`
	Path    []any  `json:"path"`
	Message string `json:"message"`
}

func (e GraphQLError) String() string {
	if len(e.Path) == 0 {
		return e.Message
	}
	segments := make([]string, len(e.Path))
	for i, segment := range e.Path {
		segments[i] = fmt.Sprint(segment)
	}
	return strings.Join(segments, ".") + ": " + e.Message
}

type PartialError struct {
	Errors []GraphQLError
}

func (e *PartialError) Error() string {
	return "GraphQL query partially failed: " + joinErrors(e.Errors)
}

type graphQLResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []GraphQLError  `json:"errors"`
}

type retryableError struct {
	cause      error
	wait       time.Duration
	serverSide bool
}

func serverSideError(cause error) *retryableError {
	return &retryableError{cause: cause, wait: serverErrorBackoff, serverSide: true}
}

func (e *retryableError) Error() string { return e.cause.Error() }

func (e *retryableError) Unwrap() error { return e.cause }

func (e *retryableError) Is(target error) bool { return e.serverSide && target == ErrServerSide }

func (c *Client) Query(ctx context.Context, query string, variables map[string]any, data any) error {
	body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
	if err != nil {
		return fmt.Errorf("failed to encode the GraphQL request: %w", err)
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		lastErr = c.queryOnce(ctx, body, data)

		var retryable *retryableError
		if lastErr == nil || !errors.As(lastErr, &retryable) {
			return lastErr
		}
		if retryable.wait > maxRateLimitWait {
			return fmt.Errorf("%w (more than %s): %w", ErrRateLimitTooLong, maxRateLimitWait, retryable.cause)
		}
		if attempt == attempts {
			return lastErr
		}
		if err := c.sleep(ctx, retryable.wait); err != nil {
			return err
		}
	}

	return lastErr
}

func (c *Client) queryOnce(ctx context.Context, requestBody []byte, data any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(requestBody))
	if err != nil {
		return fmt.Errorf("failed to build the GraphQL request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")

	response, err := c.httpClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if c.isNonRetryable(err) {
			return fmt.Errorf("GraphQL request failed: %w", err)
		}
		if redirectWasRefused(response) {
			return fmt.Errorf("GraphQL request was redirected and the redirect was refused: %w", err)
		}
		return serverSideError(fmt.Errorf("GraphQL request failed: %w", err))
	}
	defer func() { _ = response.Body.Close() }()

	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBodyBytes+1))
	if err != nil {
		return serverSideError(fmt.Errorf("failed to read the GraphQL response: %w", err))
	}
	if len(responseBody) > maxResponseBodyBytes {
		return fmt.Errorf("%w: larger than %d bytes", ErrResponseTooLarge, maxResponseBodyBytes)
	}

	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusTooManyRequests {
		return c.classifyRejection(response, responseBody)
	}
	if response.StatusCode >= http.StatusInternalServerError {
		return serverSideError(fmt.Errorf("GraphQL request failed with HTTP %d: %s", response.StatusCode, truncatedBody(responseBody)))
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GraphQL request failed with HTTP %d: %s", response.StatusCode, truncatedBody(responseBody))
	}

	var decoded graphQLResponse
	if err := json.Unmarshal(responseBody, &decoded); err != nil {
		return serverSideError(fmt.Errorf("failed to read the GraphQL response: %w", err))
	}

	if hasRateLimitedError(decoded.Errors) {
		return &retryableError{cause: fmt.Errorf("GraphQL query failed: %s", joinErrors(decoded.Errors)), wait: c.resetWait(response)}
	}
	if hasGitHubTransientError(decoded.Errors) {
		return serverSideError(fmt.Errorf("GraphQL query failed: %s", joinErrors(decoded.Errors)))
	}

	if len(decoded.Data) > 0 && string(decoded.Data) != "null" {
		if err := json.Unmarshal(decoded.Data, data); err != nil {
			return fmt.Errorf("failed to decode the GraphQL data: %w", err)
		}
	} else if len(decoded.Errors) > 0 {
		return fmt.Errorf("GraphQL query failed: %s", joinErrors(decoded.Errors))
	}

	if len(decoded.Errors) > 0 {
		return &PartialError{Errors: decoded.Errors}
	}

	return nil
}

func (c *Client) isNonRetryable(err error) bool {
	for _, target := range c.nonRetryableErrors {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func redirectWasRefused(responseReturnedWithError *http.Response) bool {
	return responseReturnedWithError != nil
}

func (c *Client) classifyRejection(response *http.Response, body []byte) error {
	cause := fmt.Errorf("GitHub rate limit or permission error (HTTP %d): %s", response.StatusCode, truncatedBody(body))

	if wait, present := retryAfter(response); present {
		return &retryableError{cause: cause, wait: wait}
	}
	if response.Header.Get(rateLimitRemainingHeader) == exhaustedRateLimitRemaining {
		return &retryableError{cause: cause, wait: c.resetWait(response)}
	}
	if strings.Contains(strings.ToLower(string(body)), secondaryRateLimitPhrase) || response.StatusCode == http.StatusTooManyRequests {
		return &retryableError{cause: cause, wait: rateLimitFallbackWait}
	}

	return cause
}

func retryAfter(response *http.Response) (time.Duration, bool) {
	raw := response.Header.Get(retryAfterHeader)
	if raw == "" {
		return 0, false
	}

	seconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return rateLimitFallbackWait, true
	}
	if seconds <= 0 {
		return 0, true
	}
	if seconds > int64(maxRateLimitWait/time.Second) {
		return maxRateLimitWait + time.Second, true
	}
	return time.Duration(seconds) * time.Second, true
}

func (c *Client) resetWait(response *http.Response) time.Duration {
	reset, err := strconv.ParseInt(response.Header.Get(rateLimitResetHeader), 10, 64)
	if err != nil {
		return rateLimitFallbackWait
	}

	untilReset := time.Unix(reset, 0).Sub(c.now())
	if untilReset > maxRateLimitWait {
		return maxRateLimitWait + time.Second
	}
	return max(untilReset, 0) + rateLimitResetMargin
}

func hasRateLimitedError(errs []GraphQLError) bool {
	for _, err := range errs {
		if err.Type == rateLimitedErrorType {
			return true
		}
	}
	return false
}

func hasGitHubTransientError(errs []GraphQLError) bool {
	for _, err := range errs {
		if strings.Contains(err.Message, githubTransientErrorPhrase) {
			return true
		}
	}
	return false
}

func joinErrors(errs []GraphQLError) string {
	messages := make([]string, len(errs))
	for i, err := range errs {
		messages[i] = err.String()
	}
	return strings.Join(messages, "; ")
}

func truncatedBody(body []byte) string {
	return strings.TrimSpace(string(body[:min(len(body), maxErrorBodyBytes)]))
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
