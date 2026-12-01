package context

import (
	"github.com/getsentry/sentry-go"
	"github.com/kumojin/repo-backup-cli/pkg/config"
	"github.com/kumojin/repo-backup-cli/pkg/monitoring"
)

func GetMonitor(cfg *config.Config) monitoring.Monitor {
	if !cfg.IsSentryEnabled() {
		return monitoring.NoMonitor{}
	}
	return monitoring.NewSentryMonitor(sentry.CurrentHub())
}
