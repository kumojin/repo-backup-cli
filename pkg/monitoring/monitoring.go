package monitoring

import (
	"time"

	"github.com/getsentry/sentry-go"
)

const (
	monitorSlug              = "repo-backup-job"
	weeklyScheduleUTC        = "0 0 * * 0"
	checkInMarginMinutes     = 30
	maxRuntimeMinutes        = 120
	failedRunsBeforeAnIssue  = 1
	okRunsBeforeRecovery     = 1
	flushTimeoutAfterCheckIn = 5 * time.Second
)

type Monitor interface {
	Run(run func() error) error
}

type NoMonitor struct{}

func (NoMonitor) Run(run func() error) error {
	return run()
}

type SentryMonitor struct {
	hub *sentry.Hub
}

func NewSentryMonitor(hub *sentry.Hub) *SentryMonitor {
	return &SentryMonitor{hub: hub}
}

func (m *SentryMonitor) Run(run func() error) error {
	defer m.hub.Flush(flushTimeoutAfterCheckIn)

	return m.hub.WithMonitor(monitorSlug, &sentry.MonitorConfig{
		Schedule:              sentry.CrontabSchedule(weeklyScheduleUTC),
		CheckInMargin:         checkInMarginMinutes,
		MaxRuntime:            maxRuntimeMinutes,
		Timezone:              "UTC",
		FailureIssueThreshold: failedRunsBeforeAnIssue,
		RecoveryThreshold:     okRunsBeforeRecovery,
	}, run)
}
