package monitoring

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingTransport struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (t *recordingTransport) Flush(time.Duration) bool              { return true }
func (t *recordingTransport) FlushWithContext(context.Context) bool { return true }
func (t *recordingTransport) Configure(sentry.ClientOptions)        {}
func (t *recordingTransport) Close()                                {}
func (t *recordingTransport) SendEvent(event *sentry.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events = append(t.events, event)
}

func newRecordedSentryMonitor(t *testing.T) (*SentryMonitor, *recordingTransport) {
	t.Helper()
	transport := &recordingTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{Dsn: "https://public@sentry.example/1", Transport: transport})
	require.NoError(t, err)
	return NewSentryMonitor(sentry.NewHub(client, sentry.NewScope())), transport
}

func TestSentryMonitorDeclaresTheWeeklyMonitorAndReportsASuccessfulRun(t *testing.T) {
	monitor, transport := newRecordedSentryMonitor(t)

	err := monitor.Run(func() error {
		time.Sleep(time.Millisecond)
		return nil
	})

	require.NoError(t, err)
	require.Len(t, transport.events, 2)
	started, finished := transport.events[0].CheckIn, transport.events[1].CheckIn
	assert.Equal(t, "repo-backup-job", started.MonitorSlug)
	assert.Equal(t, sentry.CheckInStatusInProgress, started.Status)
	assert.Equal(t, &sentry.MonitorConfig{
		Schedule:              sentry.CrontabSchedule("0 0 * * 0"),
		CheckInMargin:         30,
		MaxRuntime:            120,
		Timezone:              "UTC",
		FailureIssueThreshold: 1,
		RecoveryThreshold:     1,
	}, transport.events[0].MonitorConfig)
	assert.Equal(t, started.ID, finished.ID)
	assert.Equal(t, sentry.CheckInStatusOK, finished.Status)
	assert.Positive(t, finished.Duration)
}

func TestSentryMonitorReportsAFailedRunAndReturnsItsError(t *testing.T) {
	monitor, transport := newRecordedSentryMonitor(t)
	runFailed := errors.New("some repositories could not be backed up")

	err := monitor.Run(func() error { return runFailed })

	assert.ErrorIs(t, err, runFailed)
	require.Len(t, transport.events, 2)
	assert.Equal(t, sentry.CheckInStatusError, transport.events[1].CheckIn.Status)
}

func TestSentryMonitorReportsARunThatPanicsAsFailed(t *testing.T) {
	monitor, transport := newRecordedSentryMonitor(t)

	assert.Panics(t, func() {
		_ = monitor.Run(func() error { panic("unexpected") })
	})
	require.Len(t, transport.events, 2)
	assert.Equal(t, sentry.CheckInStatusError, transport.events[1].CheckIn.Status)
}

func TestNoMonitorRunsTheBackupAndReturnsItsError(t *testing.T) {
	runFailed := errors.New("upload failed")
	ran := false

	err := NoMonitor{}.Run(func() error {
		ran = true
		return runFailed
	})

	assert.True(t, ran)
	assert.ErrorIs(t, err, runFailed)
}
