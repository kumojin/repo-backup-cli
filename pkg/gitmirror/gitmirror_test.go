package gitmirror

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type staticTokenSource struct {
	token    string
	requests int
}

func (s *staticTokenSource) Token(context.Context) (string, error) {
	s.requests++
	return s.token, nil
}

func noBackoff(int) time.Duration { return 0 }

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func newBareRepositoryWithHistory(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	runGit(t, work, "init", "--quiet", "--initial-branch=main")
	require.NoError(t, os.WriteFile(filepath.Join(work, "README.md"), []byte("hello"), 0o600))
	runGit(t, work, "add", "README.md")
	runGit(t, work, "commit", "--quiet", "-m", "first")
	runGit(t, work, "tag", "v1.0.0")
	runGit(t, work, "checkout", "--quiet", "-b", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(work, "feature.md"), []byte("feature"), 0o600))
	runGit(t, work, "add", "feature.md")
	runGit(t, work, "commit", "--quiet", "-m", "feature")

	bare := filepath.Join(t.TempDir(), "origin.git")
	runGit(t, work, "clone", "--quiet", "--mirror", work, bare)
	return bare
}

func TestMirrorCopiesEveryRefOfTheRemote(t *testing.T) {
	remote := newBareRepositoryWithHistory(t)
	dest := filepath.Join(t.TempDir(), "git")

	err := New(&staticTokenSource{token: "ghs_installation"}, WithBackoff(noBackoff), WithAllowedProtocols("file")).
		Mirror(context.Background(), "file://"+remote, dest)

	require.NoError(t, err)
	assert.Equal(t,
		runGit(t, remote, "for-each-ref", "--format=%(refname) %(objectname)"),
		runGit(t, dest, "for-each-ref", "--format=%(refname) %(objectname)"),
	)
	assert.Equal(t, "true", runGit(t, dest, "rev-parse", "--is-bare-repository"))
}

func TestMirrorOfAnEmptyRepositoryIsASuccess(t *testing.T) {
	remote := filepath.Join(t.TempDir(), "empty.git")
	runGit(t, t.TempDir(), "init", "--quiet", "--bare", remote)
	dest := filepath.Join(t.TempDir(), "git")

	err := New(&staticTokenSource{token: "ghs_installation"}, WithBackoff(noBackoff), WithAllowedProtocols("file")).
		Mirror(context.Background(), "file://"+remote, dest)

	require.NoError(t, err)
	assert.Empty(t, runGit(t, dest, "for-each-ref"))
}

type fakeGit struct {
	path   string
	logDir string
}

func newFakeGit(t *testing.T, failFor int) *fakeGit {
	t.Helper()
	dir := t.TempDir()
	fake := &fakeGit{path: filepath.Join(dir, "git"), logDir: filepath.Join(dir, "calls")}
	require.NoError(t, os.Mkdir(fake.logDir, 0o700))

	script := `#!/bin/sh
n=$(ls "` + fake.logDir + `" | grep -c '\.args$')
n=$((n + 1))
printf '%s\n' "$@" > "` + fake.logDir + `/$n.args"
env > "` + fake.logDir + `/$n.env"
if [ "$n" -le ` + strconv.Itoa(failFor) + ` ]; then
  echo "remote: Repository not found." >&2
  exit 128
fi
eval dest=\${$#}
mkdir -p "$dest"
`
	require.NoError(t, os.WriteFile(fake.path, []byte(script), 0o700))
	return fake
}

func (f *fakeGit) calls(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(f.logDir)
	require.NoError(t, err)
	return len(entries) / 2
}

func (f *fakeGit) recorded(t *testing.T, call int, kind string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(f.logDir, strconv.Itoa(call)+"."+kind))
	require.NoError(t, err)
	return string(content)
}

func TestMirrorPassesTheTokenThroughAnIsolatedEnvironmentNeverThroughArguments(t *testing.T) {
	t.Setenv("UNRELATED_SECRET", "must-not-leak")
	t.Setenv("GIT_ASKPASS", "/usr/local/bin/askpass")
	git := newFakeGit(t, 0)
	dest := filepath.Join(t.TempDir(), "git")

	err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(git.path), WithBackoff(noBackoff)).
		Mirror(context.Background(), "https://github.com/kumojin/api.git", dest)

	require.NoError(t, err)
	args := git.recorded(t, 1, "args")
	env := git.recorded(t, 1, "env")
	assert.Equal(t, "clone\n--mirror\n--quiet\n--\nhttps://github.com/kumojin/api.git\n"+dest+"\n", args)
	assert.NotContains(t, args, "ghs_installation")
	assert.Contains(t, env, "GIT_CONFIG_KEY_0=http.https://github.com/.extraheader\n")
	assert.Contains(t, env, "GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:ghs_installation"))+"\n")
	assert.Contains(t, env, "GIT_CONFIG_GLOBAL=/dev/null\n")
	assert.Contains(t, env, "GIT_CONFIG_NOSYSTEM=1\n")
	assert.Contains(t, env, "GIT_TERMINAL_PROMPT=0\n")
	assert.Contains(t, env, "GIT_ALLOW_PROTOCOL=https\n")
	assert.Contains(t, env, "GIT_CONFIG_KEY_1=credential.helper\n")
	assert.Contains(t, env, "GIT_CONFIG_VALUE_1=\n")
	assert.Contains(t, env, "GIT_CONFIG_KEY_2=http.followRedirects\n")
	assert.Contains(t, env, "GIT_CONFIG_VALUE_2=false\n")
	assert.NotContains(t, env, "must-not-leak")
	assert.NotContains(t, env, "GIT_ASKPASS")
}

func TestMirrorRetriesFromAnEmptyDirectoryWithAFreshTokenEachTime(t *testing.T) {
	git := newFakeGit(t, 2)
	tokens := &staticTokenSource{token: "ghs_installation"}
	dest := filepath.Join(t.TempDir(), "git")
	require.NoError(t, os.MkdirAll(filepath.Join(dest, "leftover"), 0o700))

	err := New(tokens, WithGitPath(git.path), WithBackoff(noBackoff)).
		Mirror(context.Background(), "https://github.com/kumojin/api.git", dest)

	require.NoError(t, err)
	assert.Equal(t, 3, git.calls(t))
	assert.Equal(t, 3, tokens.requests)
	assert.NoDirExists(t, filepath.Join(dest, "leftover"))
}

func TestMirrorFailsAfterThreeAttemptsAndReportsGitError(t *testing.T) {
	git := newFakeGit(t, 3)

	err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(git.path), WithBackoff(noBackoff)).
		Mirror(context.Background(), "https://github.com/kumojin/api.git", filepath.Join(t.TempDir(), "git"))

	assert.ErrorContains(t, err, "after 3 attempts")
	assert.ErrorContains(t, err, "Repository not found")
	assert.NotContains(t, err.Error(), "ghs_installation")
	assert.Equal(t, 3, git.calls(t))
}

type failingTokenSource struct{ requests int }

func (s *failingTokenSource) Token(context.Context) (string, error) {
	s.requests++
	return "", errors.New("key vault unavailable")
}

func TestMirrorDoesNotRetryWhenNoInstallationTokenCanBeObtained(t *testing.T) {
	git := newFakeGit(t, 0)
	tokens := &failingTokenSource{}

	err := New(tokens, WithGitPath(git.path), WithBackoff(noBackoff)).
		Mirror(context.Background(), "https://github.com/kumojin/api.git", filepath.Join(t.TempDir(), "git"))

	assert.ErrorIs(t, err, ErrTokenUnavailable)
	assert.Equal(t, 1, tokens.requests)
	assert.Equal(t, 0, git.calls(t))
}

func TestMirrorDoesNotRetryWhenGitIsNotInstalled(t *testing.T) {
	backoffs := 0

	err := New(&staticTokenSource{token: "ghs_installation"},
		WithGitPath("git-binary-that-does-not-exist"),
		WithBackoff(func(int) time.Duration { backoffs++; return 0 }),
	).Mirror(context.Background(), "https://github.com/kumojin/api.git", filepath.Join(t.TempDir(), "git"))

	assert.ErrorIs(t, err, exec.ErrNotFound)
	assert.Equal(t, 0, backoffs)
}

func TestMirrorRefusesNonHTTPSRemotesByDefault(t *testing.T) {
	remote := newBareRepositoryWithHistory(t)

	err := New(&staticTokenSource{token: "ghs_installation"}, WithBackoff(noBackoff)).
		Mirror(context.Background(), "file://"+remote, filepath.Join(t.TempDir(), "git"))

	assert.ErrorContains(t, err, "transport 'file' not allowed")
}

func TestMirrorRejectsARelativeDestination(t *testing.T) {
	git := newFakeGit(t, 0)

	err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(git.path)).
		Mirror(context.Background(), "https://github.com/kumojin/api.git", "git")

	assert.ErrorContains(t, err, "absolute path")
	assert.Equal(t, 0, git.calls(t))
}

func TestMirrorRedactsCredentialsOfTheRemoteURLInErrors(t *testing.T) {
	git := newFakeGit(t, 3)

	err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(git.path), WithBackoff(noBackoff)).
		Mirror(context.Background(), "https://x-access-token:ghs_embedded@github.com/kumojin/api.git", filepath.Join(t.TempDir(), "git"))

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "ghs_embedded")
}

func TestMirrorStopsAHungCloneIncludingItsChildProcesses(t *testing.T) {
	script := filepath.Join(t.TempDir(), "git")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\nsleep 30 &\nsleep 30\n"), 0o700))
	started := time.Now()

	err := New(&staticTokenSource{token: "ghs_installation"},
		WithGitPath(script), WithBackoff(noBackoff), WithAttemptTimeout(200*time.Millisecond),
	).Mirror(context.Background(), "https://github.com/kumojin/api.git", filepath.Join(t.TempDir(), "git"))

	assert.ErrorContains(t, err, "timed out")
	assert.Less(t, time.Since(started), 5*time.Second)
}

func TestRefsListsEveryRefOfAMirrorWithItsObject(t *testing.T) {
	remote := newBareRepositoryWithHistory(t)
	expected := map[string]string{}
	for _, line := range strings.Split(runGit(t, remote, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		name, object, _ := strings.Cut(line, " ")
		expected[name] = object
	}

	refs, err := New(&staticTokenSource{}).Refs(context.Background(), remote)

	require.NoError(t, err)
	assert.Equal(t, expected, refs)
	assert.Contains(t, refs, "refs/tags/v1.0.0")
}

func TestRefsOfAnEmptyMirrorIsEmpty(t *testing.T) {
	remote := filepath.Join(t.TempDir(), "empty.git")
	runGit(t, t.TempDir(), "init", "--quiet", "--bare", remote)

	refs, err := New(&staticTokenSource{}).Refs(context.Background(), remote)

	require.NoError(t, err)
	assert.Empty(t, refs)
}

func TestMirrorIfExistsReportsAMissingRepositoryWithoutRetrying(t *testing.T) {
	git := newFakeGit(t, 3)

	found, err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(git.path), WithBackoff(noBackoff)).
		MirrorIfExists(context.Background(), "https://github.com/kumojin/api.wiki.git", filepath.Join(t.TempDir(), "wiki"))

	require.NoError(t, err)
	assert.False(t, found)
	assert.Equal(t, 1, git.calls(t))
}

func TestMirrorIfExistsMirrorsAnExistingRepository(t *testing.T) {
	remote := newBareRepositoryWithHistory(t)
	dest := filepath.Join(t.TempDir(), "wiki")

	found, err := New(&staticTokenSource{token: "ghs_installation"}, WithBackoff(noBackoff), WithAllowedProtocols("file")).
		MirrorIfExists(context.Background(), "file://"+remote, dest)

	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "true", runGit(t, dest, "rev-parse", "--is-bare-repository"))
}

func TestMirrorIfExistsRetriesOtherFailures(t *testing.T) {
	script := filepath.Join(t.TempDir(), "git")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\necho 'fatal: unable to access: Connection reset' >&2\nexit 128\n"), 0o700))
	backoffs := 0

	found, err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(script),
		WithBackoff(func(int) time.Duration { backoffs++; return 0 }),
	).MirrorIfExists(context.Background(), "https://github.com/kumojin/api.wiki.git", filepath.Join(t.TempDir(), "wiki"))

	assert.ErrorContains(t, err, "Connection reset")
	assert.False(t, found)
	assert.Equal(t, 2, backoffs)
}

func gitScriptFailingWith(t *testing.T, stderrPerCall ...string) (string, func() int) {
	t.Helper()
	dir := t.TempDir()
	counter := filepath.Join(dir, "count")
	script := "#!/bin/sh\nn=$(cat '" + counter + "' 2>/dev/null || echo 0)\nn=$((n + 1))\necho $n > '" + counter + "'\ncase $n in\n"
	for i, stderr := range stderrPerCall {
		script += strconv.Itoa(i+1) + ") printf '%s\\n' '" + strings.ReplaceAll(stderr, "'", `'\''`) + "' >&2; exit 128 ;;\n"
	}
	script += "esac\nexit 128\n"
	path := filepath.Join(dir, "git")
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path, func() int {
		content, err := os.ReadFile(counter)
		require.NoError(t, err)
		n, err := strconv.Atoi(strings.TrimSpace(string(content)))
		require.NoError(t, err)
		return n
	}
}

func TestMirrorIfExistsStopsAtNotFoundAfterATransientFailure(t *testing.T) {
	git, calls := gitScriptFailingWith(t,
		"fatal: unable to access: Connection reset",
		"fatal: repository 'https://github.com/kumojin/api.wiki.git/' not found",
	)

	found, err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(git), WithBackoff(noBackoff)).
		MirrorIfExists(context.Background(), "https://github.com/kumojin/api.wiki.git", filepath.Join(t.TempDir(), "wiki"))

	require.NoError(t, err)
	assert.False(t, found)
	assert.Equal(t, 2, calls())
}

func TestMirrorIfExistsDoesNotMistakeAnUnrelatedNotFoundForAMissingRepository(t *testing.T) {
	git, calls := gitScriptFailingWith(t,
		"fatal: unable to access: CA file not found",
		"fatal: unable to access: CA file not found",
		"fatal: unable to access: CA file not found",
	)

	found, err := New(&staticTokenSource{token: "ghs_installation"}, WithGitPath(git), WithBackoff(noBackoff)).
		MirrorIfExists(context.Background(), "https://github.com/kumojin/api.wiki.git", filepath.Join(t.TempDir(), "wiki"))

	assert.ErrorContains(t, err, "CA file not found")
	assert.False(t, found)
	assert.Equal(t, 3, calls())
}
