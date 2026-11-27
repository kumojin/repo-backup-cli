package uc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	gh "github.com/google/go-github/v93/github"
	"github.com/kumojin/repo-backup-cli/pkg/ghgraphql"
	"github.com/kumojin/repo-backup-cli/pkg/githubapp"
	"github.com/kumojin/repo-backup-cli/pkg/gitmirror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type archiveEntry struct {
	name    string
	content string
	header  tar.Header
}

func readArchive(t *testing.T, archive []byte) []archiveEntry {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	require.NoError(t, err)
	reader := tar.NewReader(gz)

	var entries []archiveEntry
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return entries
		}
		require.NoError(t, err)
		content, err := io.ReadAll(reader)
		require.NoError(t, err)
		entries = append(entries, archiveEntry{name: header.Name, content: string(content), header: *header})
	}
}

func entryNames(entries []archiveEntry) []string {
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.name
	}
	return names
}

func readManifest(t *testing.T, entries []archiveEntry) Manifest {
	t.Helper()
	last := entries[len(entries)-1]
	require.Equal(t, "manifest.json", last.name)
	var manifest Manifest
	require.NoError(t, json.Unmarshal([]byte(last.content), &manifest))
	return manifest
}

func privateRepo(name string) gh.Repository {
	return gh.Repository{
		Name:          new(name),
		CloneURL:      new("https://github.com/kumojin/" + name + ".git"),
		DefaultBranch: new("main"),
		Archived:      new(false),
		Description:   new(name + " service"),
		Visibility:    new("private"),
		Topics:        []string{"backend"},
	}
}

func mirrorSucceeds(mirrorer *MockRepositoryMirrorer, repo string) {
	mirrorer.EXPECT().
		Mirror(mock.Anything, "https://github.com/kumojin/"+repo+".git", mock.Anything).
		Run(func(_ context.Context, _ string, dest string) {
			_ = os.MkdirAll(filepath.Join(dest, "refs", "heads"), 0o700)
			_ = os.WriteFile(filepath.Join(dest, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600)
		}).
		Return(nil)
	mirrorer.EXPECT().
		Refs(mock.Anything, mock.Anything).
		Return(map[string]string{"refs/heads/main": repo + "-sha"}, nil).Once()
}

func newMirrorBackupUseCase(t *testing.T, repos []gh.Repository) (*MockListPrivateReposUseCase, *MockRepositoryMirrorer, MirrorBackupUseCase) {
	t.Helper()
	previousClock := getCurrentTime
	getCurrentTime = func() time.Time { return time.Date(2026, 11, 29, 0, 0, 5, 0, time.UTC) }
	t.Cleanup(func() { getCurrentTime = previousClock })
	lister := NewMockListPrivateReposUseCase(t)
	if repos != nil {
		lister.EXPECT().Do(mock.Anything, "kumojin").Return(repos, nil)
	}
	mirrorer := NewMockRepositoryMirrorer(t)
	return lister, mirrorer, NewMirrorBackupUseCase(lister, mirrorer, &fakeMetadataExporter{issues: "[]", pulls: "[]"})
}

type fakeMetadataExporter struct {
	issues   string
	pulls    string
	warnings []string
	err      error
	pullsErr error
}

func (f *fakeMetadataExporter) ExportPulls(_ context.Context, _ string, _ string, out io.Writer) ([]string, error) {
	if f.pullsErr != nil {
		return nil, f.pullsErr
	}
	_, err := io.WriteString(out, f.pulls)
	return nil, err
}

func (f *fakeMetadataExporter) ExportIssues(_ context.Context, _ string, _ string, out io.Writer) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	_, err := io.WriteString(out, f.issues)
	return f.warnings, err
}

func newMirrorBackupUseCaseExporting(t *testing.T, repos []gh.Repository, exporter *fakeMetadataExporter) (*MockRepositoryMirrorer, MirrorBackupUseCase) {
	t.Helper()
	lister, mirrorer, _ := newMirrorBackupUseCase(t, repos)
	return mirrorer, NewMirrorBackupUseCase(lister, mirrorer, exporter)
}

func TestMirrorBackupUseCase_ArchivesEveryRepositoryThenTheManifest(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{privateRepo("api"), privateRepo("web")})
	mirrorSucceeds(mirrorer, "api")
	mirrorSucceeds(mirrorer, "web")
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	require.NoError(t, err)
	entries := readArchive(t, archive.Bytes())
	assert.Equal(t, []string{
		"repos/api/git/", "repos/api/git/HEAD", "repos/api/git/refs/", "repos/api/git/refs/heads/", "repos/api/issues.json", "repos/api/pulls.json",
		"repos/web/git/", "repos/web/git/HEAD", "repos/web/git/refs/", "repos/web/git/refs/heads/", "repos/web/issues.json", "repos/web/pulls.json",
		"manifest.json",
	}, entryNames(entries))
	assert.Equal(t, "ref: refs/heads/main\n", entries[1].content)
	for _, entry := range entries {
		assert.Zero(t, entry.header.Uid, entry.name)
		assert.Zero(t, entry.header.Gid, entry.name)
		assert.Empty(t, entry.header.Uname, entry.name)
		assert.Empty(t, entry.header.Gname, entry.name)
	}
	assert.Equal(t, Manifest{
		CreatedAt:    time.Date(2026, 11, 29, 0, 0, 5, 0, time.UTC),
		Organization: "kumojin",
		Repositories: []ManifestRepository{
			{Name: "api", DefaultBranch: "main", Archived: false, Description: "api service", Visibility: "private", Topics: []string{"backend"}, Refs: map[string]string{"refs/heads/main": "api-sha"}},
			{Name: "web", DefaultBranch: "main", Archived: false, Description: "web service", Visibility: "private", Topics: []string{"backend"}, Refs: map[string]string{"refs/heads/main": "web-sha"}},
		},
		Failures: []ManifestFailure{},
	}, readManifest(t, entries))
}

func TestMirrorBackupUseCase_LeavesAFailedRepositoryOutAndReportsIt(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{privateRepo("api"), privateRepo("web")})
	mirrorer.EXPECT().
		Mirror(mock.Anything, "https://github.com/kumojin/api.git", mock.Anything).
		Run(func(_ context.Context, _ string, dest string) {
			_ = os.MkdirAll(dest, 0o700)
			_ = os.WriteFile(filepath.Join(dest, "partial"), []byte("half a clone"), 0o600)
		}).
		Return(errors.New("git mirror failed after 3 attempts: Repository not found"))
	mirrorSucceeds(mirrorer, "web")
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	assert.ErrorIs(t, err, ErrPartialBackup)
	assert.ErrorContains(t, err, "api")
	entries := readArchive(t, archive.Bytes())
	assert.NotContains(t, entryNames(entries), "repos/api/git/partial")
	assert.Contains(t, entryNames(entries), "repos/web/git/HEAD")
	manifest := readManifest(t, entries)
	require.Len(t, manifest.Repositories, 1)
	assert.Equal(t, "web", manifest.Repositories[0].Name)
	assert.Equal(t, []ManifestFailure{{Name: "api", Reason: "git mirror failed after 3 attempts: Repository not found"}}, manifest.Failures)
}

func TestMirrorBackupUseCase_AbortsWhenNoInstallationTokenCanBeObtained(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{privateRepo("api"), privateRepo("web")})
	mirrorer.EXPECT().
		Mirror(mock.Anything, "https://github.com/kumojin/api.git", mock.Anything).
		Return(gitmirror.ErrTokenUnavailable)

	err := useCase.Do(context.Background(), "kumojin", io.Discard)

	assert.ErrorIs(t, err, gitmirror.ErrTokenUnavailable)
	assert.NotErrorIs(t, err, ErrPartialBackup)
}

func TestMirrorBackupUseCase_AbortsWhenRepositoriesCannotBeListed(t *testing.T) {
	lister, _, useCase := newMirrorBackupUseCase(t, nil)
	lister.EXPECT().Do(mock.Anything, "kumojin").Return(nil, ErrNoPrivateRepository)

	err := useCase.Do(context.Background(), "kumojin", io.Discard)

	assert.ErrorIs(t, err, ErrNoPrivateRepository)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("upload connection reset") }

func TestMirrorBackupUseCase_AbortsWhenTheArchiveCannotBeWritten(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{privateRepo("api")})
	mirrorSucceeds(mirrorer, "api")

	err := useCase.Do(context.Background(), "kumojin", failingWriter{})

	assert.ErrorContains(t, err, "upload connection reset")
	assert.NotErrorIs(t, err, ErrPartialBackup)
}

func TestMirrorBackupUseCase_TreatsUnreadableRefsAsARepositoryFailure(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{privateRepo("api")})
	mirrorer.EXPECT().Mirror(mock.Anything, mock.Anything, mock.Anything).Return(nil)
	mirrorer.EXPECT().Refs(mock.Anything, mock.Anything).Return(nil, errors.New("failed to list the mirror's refs"))
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	assert.ErrorIs(t, err, ErrPartialBackup)
	manifest := readManifest(t, readArchive(t, archive.Bytes()))
	assert.Empty(t, manifest.Repositories)
	assert.Equal(t, []ManifestFailure{{Name: "api", Reason: "failed to list the mirror's refs"}}, manifest.Failures)
}

func TestMirrorBackupUseCase_StillWritesTheManifestWhenEveryRepositoryFails(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{privateRepo("api"), privateRepo("web")})
	mirrorer.EXPECT().Mirror(mock.Anything, mock.Anything, mock.Anything).Return(errors.New("clone failed"))
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	assert.ErrorIs(t, err, ErrPartialBackup)
	entries := readArchive(t, archive.Bytes())
	assert.Equal(t, []string{"manifest.json"}, entryNames(entries))
	assert.Len(t, readManifest(t, entries).Failures, 2)
}

func TestMirrorBackupUseCase_StopsWhenTheRunIsCancelled(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{privateRepo("api"), privateRepo("web")})
	ctx, cancel := context.WithCancel(context.Background())
	mirrorer.EXPECT().
		Mirror(mock.Anything, "https://github.com/kumojin/api.git", mock.Anything).
		Run(func(context.Context, string, string) { cancel() }).
		Return(context.Canceled)

	err := useCase.Do(ctx, "kumojin", io.Discard)

	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrPartialBackup)
}

func TestMirrorBackupUseCase_RejectsARepositoryNameThatIsNotAPlainPathSegment(t *testing.T) {
	invalid := privateRepo("..")
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{invalid, privateRepo("web")})
	mirrorSucceeds(mirrorer, "web")
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	assert.ErrorIs(t, err, ErrPartialBackup)
	manifest := readManifest(t, readArchive(t, archive.Bytes()))
	require.Len(t, manifest.Failures, 1)
	assert.Equal(t, "..", manifest.Failures[0].Name)
}

func TestMirrorBackupUseCase_RecordsMissingTopicsAsAnEmptyList(t *testing.T) {
	repo := privateRepo("api")
	repo.Topics = nil
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{repo})
	mirrorSucceeds(mirrorer, "api")
	var archive bytes.Buffer

	require.NoError(t, useCase.Do(context.Background(), "kumojin", &archive))

	entries := readArchive(t, archive.Bytes())
	assert.Contains(t, entries[len(entries)-1].content, `"topics": []`)
}

func repoWithWiki(name string) gh.Repository {
	repo := privateRepo(name)
	repo.HasWiki = new(true)
	return repo
}

func TestMirrorBackupUseCase_ArchivesTheWikiNextToTheRepository(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{repoWithWiki("api")})
	mirrorSucceeds(mirrorer, "api")
	mirrorer.EXPECT().
		MirrorIfExists(mock.Anything, "https://github.com/kumojin/api.wiki.git", mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, dest string) (bool, error) {
			_ = os.MkdirAll(dest, 0o700)
			_ = os.WriteFile(filepath.Join(dest, "HEAD"), []byte("ref: refs/heads/master\n"), 0o600)
			return true, nil
		})
	var archive bytes.Buffer

	require.NoError(t, useCase.Do(context.Background(), "kumojin", &archive))

	entries := readArchive(t, archive.Bytes())
	assert.Contains(t, entryNames(entries), "repos/api/wiki/HEAD")
	assert.True(t, readManifest(t, entries).Repositories[0].Wiki)
}

func TestMirrorBackupUseCase_DoesNotLookForAWikiWhenTheRepositoryHasNone(t *testing.T) {
	repo := privateRepo("api")
	repo.HasWiki = new(false)
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{repo})
	mirrorSucceeds(mirrorer, "api")
	var archive bytes.Buffer

	require.NoError(t, useCase.Do(context.Background(), "kumojin", &archive))

	mirrorer.AssertNotCalled(t, "MirrorIfExists", mock.Anything, mock.Anything, mock.Anything)
	assert.False(t, readManifest(t, readArchive(t, archive.Bytes())).Repositories[0].Wiki)
}

func TestMirrorBackupUseCase_TreatsAnEnabledButEmptyWikiAsNoWiki(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{repoWithWiki("api")})
	mirrorSucceeds(mirrorer, "api")
	mirrorer.EXPECT().MirrorIfExists(mock.Anything, mock.Anything, mock.Anything).Return(false, nil)
	var archive bytes.Buffer

	require.NoError(t, useCase.Do(context.Background(), "kumojin", &archive))

	entries := readArchive(t, archive.Bytes())
	for _, name := range entryNames(entries) {
		assert.NotContains(t, name, "repos/api/wiki")
	}
	assert.False(t, readManifest(t, entries).Repositories[0].Wiki)
}

func TestMirrorBackupUseCase_LeavesTheRepositoryOutWhenItsWikiCannotBeMirrored(t *testing.T) {
	_, mirrorer, useCase := newMirrorBackupUseCase(t, []gh.Repository{repoWithWiki("api")})
	mirrorer.EXPECT().Mirror(mock.Anything, mock.Anything, mock.Anything).Return(nil)
	mirrorer.EXPECT().Refs(mock.Anything, mock.Anything).Return(map[string]string{}, nil)
	mirrorer.EXPECT().MirrorIfExists(mock.Anything, mock.Anything, mock.Anything).Return(false, errors.New("Connection reset"))
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	assert.ErrorIs(t, err, ErrPartialBackup)
	manifest := readManifest(t, readArchive(t, archive.Bytes()))
	assert.Empty(t, manifest.Repositories)
	assert.Equal(t, "api", manifest.Failures[0].Name)
}

func TestMirrorBackupUseCase_ArchivesTheIssuesNextToTheRepository(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api")}, &fakeMetadataExporter{issues: `[{"number":1}]`, pulls: "[]"})
	mirrorSucceeds(mirrorer, "api")
	var archive bytes.Buffer

	require.NoError(t, useCase.Do(context.Background(), "kumojin", &archive))

	entries := readArchive(t, archive.Bytes())
	for _, entry := range entries {
		if entry.name == "repos/api/issues.json" {
			assert.JSONEq(t, `[{"number":1}]`, entry.content)
			return
		}
	}
	t.Fatalf("repos/api/issues.json missing from %v", entryNames(entries))
}

func TestMirrorBackupUseCase_RecordsTheExportWarningsInTheManifest(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api")}, &fakeMetadataExporter{
		issues:   "[]",
		pulls:    "[]",
		warnings: []string{"GraphQL query partially failed: repository.issues.nodes.0.author: Could not resolve to a User"},
	})
	mirrorSucceeds(mirrorer, "api")
	var archive bytes.Buffer

	require.NoError(t, useCase.Do(context.Background(), "kumojin", &archive))

	manifest := readManifest(t, readArchive(t, archive.Bytes()))
	assert.Equal(t, []string{"GraphQL query partially failed: repository.issues.nodes.0.author: Could not resolve to a User"}, manifest.Repositories[0].Warnings)
}

func TestMirrorBackupUseCase_LeavesTheRepositoryOutWhenItsIssuesCannotBeExported(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api")}, &fakeMetadataExporter{err: errors.New("GraphQL request failed with HTTP 502")})
	mirrorSucceeds(mirrorer, "api")
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	assert.ErrorIs(t, err, ErrPartialBackup)
	assert.Equal(t, "api", readManifest(t, readArchive(t, archive.Bytes())).Failures[0].Name)
}

func TestMirrorBackupUseCase_AbortsWhenTheTokenIsUnavailableDuringTheExport(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api"), privateRepo("web")}, &fakeMetadataExporter{
		err: fmt.Errorf("GraphQL request failed: %w", githubapp.ErrTokenUnavailable),
	})
	mirrorSucceeds(mirrorer, "api")

	err := useCase.Do(context.Background(), "kumojin", io.Discard)

	assert.ErrorIs(t, err, githubapp.ErrTokenUnavailable)
	assert.NotErrorIs(t, err, ErrPartialBackup)
}

func TestMirrorBackupUseCase_AbortsWhenTheRateLimitResetsTooLateDuringTheExport(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api"), privateRepo("web")}, &fakeMetadataExporter{
		err: fmt.Errorf("failed to export the issues: %w", ghgraphql.ErrRateLimitTooLong),
	})
	mirrorSucceeds(mirrorer, "api")

	err := useCase.Do(context.Background(), "kumojin", io.Discard)

	assert.ErrorIs(t, err, ghgraphql.ErrRateLimitTooLong)
	assert.NotErrorIs(t, err, ErrPartialBackup)
}

func TestMirrorBackupUseCase_AbortsWhenGitHubRedirectsTheExportToAnotherHost(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api"), privateRepo("web")}, &fakeMetadataExporter{
		err: fmt.Errorf("failed to export the issues: %w", githubapp.ErrRedirectToAnotherHost),
	})
	mirrorSucceeds(mirrorer, "api")

	err := useCase.Do(context.Background(), "kumojin", io.Discard)

	assert.ErrorIs(t, err, githubapp.ErrRedirectToAnotherHost)
	assert.NotErrorIs(t, err, ErrPartialBackup)
}

func TestMirrorBackupUseCase_ArchivesThePullRequestsNextToTheRepository(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api")}, &fakeMetadataExporter{issues: "[]", pulls: `[{"number":12}]`})
	mirrorSucceeds(mirrorer, "api")
	var archive bytes.Buffer

	require.NoError(t, useCase.Do(context.Background(), "kumojin", &archive))

	for _, entry := range readArchive(t, archive.Bytes()) {
		if entry.name == "repos/api/pulls.json" {
			assert.JSONEq(t, `[{"number":12}]`, entry.content)
			return
		}
	}
	t.Fatal("repos/api/pulls.json missing from the archive")
}

func TestMirrorBackupUseCase_LeavesTheRepositoryOutWhenItsPullRequestsCannotBeExported(t *testing.T) {
	mirrorer, useCase := newMirrorBackupUseCaseExporting(t, []gh.Repository{privateRepo("api")}, &fakeMetadataExporter{issues: "[]", pullsErr: errors.New("GraphQL request failed with HTTP 502")})
	mirrorSucceeds(mirrorer, "api")
	var archive bytes.Buffer

	err := useCase.Do(context.Background(), "kumojin", &archive)

	assert.ErrorIs(t, err, ErrPartialBackup)
	assert.Equal(t, "api", readManifest(t, readArchive(t, archive.Bytes())).Failures[0].Name)
}
