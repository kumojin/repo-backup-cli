package gitmirror

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	attempts                      = 3
	authenticatedHost             = "https://github.com/"
	defaultAllowedProtocols       = "https"
	defaultAttemptTimeout         = 20 * time.Minute
	refsTimeout                   = time.Minute
	waitDelayAfterKill            = 10 * time.Second
	stalledTransferBytesPerSecond = 1000
	stalledTransferSeconds        = 60
	maxReportedStderrBytes        = 2048
	installationTokenUser         = "x-access-token"
)

var (
	ErrTokenUnavailable   = errors.New("installation token unavailable")
	errRepositoryNotFound = errors.New("repository not found")

	gitHubRepositoryNotFound = regexp.MustCompile(`(?m)^(remote: Repository not found\.|fatal: repository '[^']*' not found)$`)
)

type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type BackoffFunc func(failedAttempt int) time.Duration

type Mirrorer struct {
	tokens           TokenSource
	gitPath          string
	allowedProtocols string
	attemptTimeout   time.Duration
	backoff          BackoffFunc
}

type Option func(*Mirrorer)

func WithBackoff(backoff BackoffFunc) Option {
	return func(m *Mirrorer) { m.backoff = backoff }
}

func WithGitPath(gitPath string) Option {
	return func(m *Mirrorer) { m.gitPath = gitPath }
}

func WithAllowedProtocols(protocols ...string) Option {
	return func(m *Mirrorer) { m.allowedProtocols = strings.Join(protocols, ":") }
}

func WithAttemptTimeout(timeout time.Duration) Option {
	return func(m *Mirrorer) { m.attemptTimeout = timeout }
}

func New(tokens TokenSource, opts ...Option) *Mirrorer {
	m := &Mirrorer{
		tokens:           tokens,
		gitPath:          "git",
		allowedProtocols: defaultAllowedProtocols,
		attemptTimeout:   defaultAttemptTimeout,
		backoff:          exponentialBackoff,
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

func exponentialBackoff(failedAttempt int) time.Duration {
	return time.Duration(1<<failedAttempt) * time.Second
}

func (m *Mirrorer) Mirror(ctx context.Context, remoteURL string, dest string) error {
	return m.mirror(ctx, remoteURL, dest, false)
}

func (m *Mirrorer) MirrorIfExists(ctx context.Context, remoteURL string, dest string) (bool, error) {
	err := m.mirror(ctx, remoteURL, dest, true)
	if errors.Is(err, errRepositoryNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (m *Mirrorer) mirror(ctx context.Context, remoteURL string, dest string, missingIsFinal bool) error {
	if !filepath.IsAbs(dest) {
		return fmt.Errorf("git mirror destination must be an absolute path, got %q", dest)
	}

	var lastErr error

	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 {
			if err := sleep(ctx, m.backoff(attempt-1)); err != nil {
				return err
			}
		}

		lastErr = m.cloneOnce(ctx, remoteURL, dest)
		if lastErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(lastErr, ErrTokenUnavailable) || errors.Is(lastErr, exec.ErrNotFound) {
			return lastErr
		}
		if missingIsFinal && errors.Is(lastErr, errRepositoryNotFound) {
			return lastErr
		}
	}

	return fmt.Errorf("git mirror of %s failed after %d attempts: %w", redact(remoteURL), attempts, lastErr)
}

func (m *Mirrorer) cloneOnce(ctx context.Context, remoteURL string, dest string) error {
	if err := os.RemoveAll(dest); err != nil {
		return fmt.Errorf("failed to reset %s: %w", dest, err)
	}

	token, err := m.tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTokenUnavailable, err)
	}

	attemptCtx, cancel := context.WithTimeout(ctx, m.attemptTimeout)
	defer cancel()

	stderr := &boundedBuffer{limit: maxReportedStderrBytes}
	cmd := exec.CommandContext(attemptCtx, m.gitPath, "clone", "--mirror", "--quiet", "--", remoteURL, dest)
	cmd.Env = m.isolatedEnv(installationTokenHeader(token))
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = waitDelayAfterKill

	if err := cmd.Run(); err != nil {
		if attemptCtx.Err() != nil && ctx.Err() == nil {
			return fmt.Errorf("git clone timed out after %s: %w", m.attemptTimeout, attemptCtx.Err())
		}
		gitError := strings.TrimSpace(stderr.String())
		if gitHubRepositoryNotFound.MatchString(gitError) {
			return fmt.Errorf("%w: %w: %s", errRepositoryNotFound, err, gitError)
		}
		return fmt.Errorf("%w: %s", err, gitError)
	}

	return nil
}

func (m *Mirrorer) Refs(ctx context.Context, gitDir string) (map[string]string, error) {
	refsCtx, cancel := context.WithTimeout(ctx, refsTimeout)
	defer cancel()

	var stdout bytes.Buffer
	stderr := &boundedBuffer{limit: maxReportedStderrBytes}
	cmd := exec.CommandContext(refsCtx, m.gitPath, "--git-dir", gitDir, "for-each-ref", "--format=%(refname) %(objectname)")
	cmd.Env = m.isolatedEnv()
	cmd.Stdout = &stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("failed to list the mirror's refs: %w: %s", err, strings.TrimSpace(stderr.String()))
	}

	refs := map[string]string{}
	for line := range strings.Lines(stdout.String()) {
		name, object, found := strings.Cut(strings.TrimSpace(line), " ")
		if found {
			refs[name] = object
		}
	}

	return refs, nil
}

type gitConfigEntry struct {
	key   string
	value string
}

func (m *Mirrorer) isolatedEnv(extraConfig ...gitConfigEntry) []string {
	gitConfig := append(extraConfig,
		gitConfigEntry{"credential.helper", ""},
		gitConfigEntry{"http.followRedirects", "false"},
		gitConfigEntry{"http.lowSpeedLimit", strconv.Itoa(stalledTransferBytesPerSecond)},
		gitConfigEntry{"http.lowSpeedTime", strconv.Itoa(stalledTransferSeconds)},
	)

	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=" + m.allowedProtocols,
		"GIT_CONFIG_COUNT=" + strconv.Itoa(len(gitConfig)),
	}
	for i, entry := range gitConfig {
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, entry.key),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, entry.value),
		)
	}

	return env
}

func installationTokenHeader(token string) gitConfigEntry {
	basicCredentials := base64.StdEncoding.EncodeToString([]byte(installationTokenUser + ":" + token))
	return gitConfigEntry{"http." + authenticatedHost + ".extraheader", "AUTHORIZATION: basic " + basicCredentials}
}

func redact(remoteURL string) string {
	parsed, err := url.Parse(remoteURL)
	if err != nil {
		return "<unparseable remote URL>"
	}
	return parsed.Redacted()
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type boundedBuffer struct {
	limit int
	data  []byte
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - len(b.data); room > 0 {
		b.data = append(b.data, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	end := len(b.data)
	for end > 0 && !utf8.Valid(b.data[:end]) {
		end--
	}
	return string(b.data[:end])
}
