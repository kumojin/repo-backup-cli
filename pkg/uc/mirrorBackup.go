package uc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	gh "github.com/google/go-github/v93/github"
	"github.com/kumojin/repo-backup-cli/pkg/ghgraphql"
	"github.com/kumojin/repo-backup-cli/pkg/githubapp"
	"github.com/kumojin/repo-backup-cli/pkg/gitmirror"
	"github.com/kumojin/repo-backup-cli/pkg/logging"
)

const manifestEntryName = "manifest.json"

var gitHubRepositoryName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

var ErrPartialBackup = errors.New("some parts of the organization could not be backed up")

type RepositoryMirrorer interface {
	Mirror(ctx context.Context, remoteURL string, dest string) error
	MirrorIfExists(ctx context.Context, remoteURL string, dest string) (bool, error)
	Refs(ctx context.Context, gitDir string) (map[string]string, error)
}

type MetadataExporter interface {
	ExportIssues(ctx context.Context, owner string, name string, out io.Writer) ([]string, error)
	ExportPulls(ctx context.Context, owner string, name string, out io.Writer) ([]string, error)
	ExportLabels(ctx context.Context, owner string, name string, out io.Writer) ([]string, error)
	ExportMilestones(ctx context.Context, owner string, name string, out io.Writer) ([]string, error)
	ExportCommitComments(ctx context.Context, owner string, name string, out io.Writer) ([]string, error)
	ExportBranchProtections(ctx context.Context, owner string, name string, out io.Writer) ([]string, error)
	ExportTeams(ctx context.Context, organization string, out io.Writer) ([]string, error)
}

type metadataExport struct {
	fileName string
	export   func(ctx context.Context, owner string, name string, out io.Writer) ([]string, error)
}

func (uc *mirrorBackupUseCase) metadataExports() []metadataExport {
	return []metadataExport{
		{fileName: "issues.json", export: uc.metadataExporter.ExportIssues},
		{fileName: "pulls.json", export: uc.metadataExporter.ExportPulls},
		{fileName: "labels.json", export: uc.metadataExporter.ExportLabels},
		{fileName: "milestones.json", export: uc.metadataExporter.ExportMilestones},
		{fileName: "commit_comments.json", export: uc.metadataExporter.ExportCommitComments},
		{fileName: "branch_protections.json", export: uc.metadataExporter.ExportBranchProtections},
	}
}

type Manifest struct {
	CreatedAt     time.Time            `json:"createdAt"`
	Organization  string               `json:"organization"`
	Repositories  []ManifestRepository `json:"repositories"`
	Failures      []ManifestFailure    `json:"failures"`
	TeamsWarnings []string             `json:"teamsWarnings,omitempty"`
	TeamsError    string               `json:"teamsError,omitempty"`
}

type ManifestRepository struct {
	Name          string            `json:"name"`
	DefaultBranch string            `json:"defaultBranch"`
	Archived      bool              `json:"archived"`
	Description   string            `json:"description"`
	Visibility    string            `json:"visibility"`
	Topics        []string          `json:"topics"`
	Refs          map[string]string `json:"refs"`
	Wiki          bool              `json:"wiki"`
	Warnings      []string          `json:"warnings,omitempty"`
}

type ManifestFailure struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type MirrorBackupUseCase interface {
	Do(ctx context.Context, organization string, archive io.Writer) error
}

type mirrorBackupUseCase struct {
	listPrivateReposUseCase ListPrivateReposUseCase
	mirrorer                RepositoryMirrorer
	metadataExporter        MetadataExporter
}

func NewMirrorBackupUseCase(
	listPrivateReposUseCase ListPrivateReposUseCase,
	mirrorer RepositoryMirrorer,
	metadataExporter MetadataExporter,
) MirrorBackupUseCase {
	return &mirrorBackupUseCase{
		listPrivateReposUseCase: listPrivateReposUseCase,
		mirrorer:                mirrorer,
		metadataExporter:        metadataExporter,
	}
}

func (uc *mirrorBackupUseCase) Do(ctx context.Context, organization string, archive io.Writer) error {
	manifest := Manifest{
		CreatedAt:    getCurrentTime().UTC(),
		Organization: organization,
		Repositories: []ManifestRepository{},
		Failures:     []ManifestFailure{},
	}

	repos, err := uc.listPrivateReposUseCase.Do(ctx, organization)
	if err != nil {
		return fmt.Errorf("failed to list private repositories: %w", err)
	}

	workDir, err := os.MkdirTemp("", "rbk-backup-*")
	if err != nil {
		return fmt.Errorf("failed to create a working directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	writer, err := newArchiveWriter(archive)
	if err != nil {
		return err
	}
	logger := logging.NewLogger(ctx).With(slog.String("organization", organization))

	teamsWarnings, err := uc.backUpTeams(ctx, workDir, organization, writer)
	if err != nil {
		var teamsErr *repositoryError
		if !errors.As(err, &teamsErr) {
			return err
		}
		logger.Warn("teams left out of the backup", slog.String("reason", err.Error()))
		manifest.TeamsError = err.Error()
	}
	manifest.TeamsWarnings = teamsWarnings

	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return err
		}

		backedUp, err := uc.backUpRepository(ctx, workDir, organization, repo, writer)
		if err != nil {
			var repoErr *repositoryError
			if !errors.As(err, &repoErr) {
				return err
			}
			logger.Warn("repository left out of the backup", slog.String("repository", repo.GetName()), slog.String("reason", repoErr.Error()))
			manifest.Failures = append(manifest.Failures, ManifestFailure{Name: repo.GetName(), Reason: repoErr.Error()})
			continue
		}
		manifest.Repositories = append(manifest.Repositories, backedUp)
	}

	if err := writer.addJSON(manifestEntryName, manifest); err != nil {
		return err
	}
	if err := writer.close(); err != nil {
		return err
	}

	if failed := failedParts(manifest); failed != "" {
		return fmt.Errorf("%w: %s", ErrPartialBackup, failed)
	}

	return nil
}

type repositoryError struct {
	cause error
}

func (e *repositoryError) Error() string { return e.cause.Error() }

func (e *repositoryError) Unwrap() error { return e.cause }

func (uc *mirrorBackupUseCase) backUpTeams(ctx context.Context, workDir string, organization string, writer *archiveWriter) ([]string, error) {
	teamsFile := filepath.Join(workDir, "teams.json")

	warnings, err := exportToFile(teamsFile, func(out io.Writer) ([]string, error) {
		return uc.metadataExporter.ExportTeams(ctx, organization, out)
	})
	if err != nil {
		return nil, classifyRepositoryError(ctx, err)
	}

	return warnings, writer.addFile(ctx, "org/teams.json", teamsFile)
}

func classifyRepositoryError(ctx context.Context, err error) error {
	if ctx.Err() != nil || errors.Is(err, gitmirror.ErrTokenUnavailable) || errors.Is(err, githubapp.ErrTokenUnavailable) || errors.Is(err, githubapp.ErrRedirectToAnotherHost) || errors.Is(err, ghgraphql.ErrRateLimitTooLong) {
		return err
	}
	return &repositoryError{cause: err}
}

func (uc *mirrorBackupUseCase) backUpRepository(ctx context.Context, workDir string, organization string, repo gh.Repository, writer *archiveWriter) (ManifestRepository, error) {
	if !gitHubRepositoryName.MatchString(repo.GetName()) || repo.GetName() == "." || repo.GetName() == ".." {
		return ManifestRepository{}, &repositoryError{cause: fmt.Errorf("repository name %q is not a valid path segment", repo.GetName())}
	}

	repoDir, err := os.MkdirTemp(workDir, "repo-*")
	if err != nil {
		return ManifestRepository{}, fmt.Errorf("failed to create a working directory for %s: %w", repo.GetName(), err)
	}
	defer func() { _ = os.RemoveAll(repoDir) }()

	gitDir := filepath.Join(repoDir, "git")

	if err := uc.mirrorer.Mirror(ctx, repo.GetCloneURL(), gitDir); err != nil {
		return ManifestRepository{}, classifyRepositoryError(ctx, err)
	}

	refs, err := uc.mirrorer.Refs(ctx, gitDir)
	if err != nil {
		return ManifestRepository{}, classifyRepositoryError(ctx, err)
	}

	wikiDir := filepath.Join(repoDir, "wiki")
	hasWiki := false
	if repo.GetHasWiki() {
		hasWiki, err = uc.mirrorer.MirrorIfExists(ctx, wikiCloneURL(repo.GetCloneURL()), wikiDir)
		if err != nil {
			return ManifestRepository{}, classifyRepositoryError(ctx, err)
		}
	}

	var warnings []string
	for _, export := range uc.metadataExports() {
		exportWarnings, err := exportToFile(filepath.Join(repoDir, export.fileName), func(out io.Writer) ([]string, error) {
			return export.export(ctx, organization, repo.GetName(), out)
		})
		if err != nil {
			return ManifestRepository{}, classifyRepositoryError(ctx, err)
		}
		warnings = append(warnings, exportWarnings...)
	}

	if err := writer.addDirectory(ctx, path.Join("repos", repo.GetName(), "git"), gitDir); err != nil {
		return ManifestRepository{}, err
	}
	if hasWiki {
		if err := writer.addDirectory(ctx, path.Join("repos", repo.GetName(), "wiki"), wikiDir); err != nil {
			return ManifestRepository{}, err
		}
	}
	for _, export := range uc.metadataExports() {
		if err := writer.addFile(ctx, path.Join("repos", repo.GetName(), export.fileName), filepath.Join(repoDir, export.fileName)); err != nil {
			return ManifestRepository{}, err
		}
	}

	return ManifestRepository{
		Name:          repo.GetName(),
		DefaultBranch: repo.GetDefaultBranch(),
		Archived:      repo.GetArchived(),
		Description:   repo.GetDescription(),
		Visibility:    repo.GetVisibility(),
		Topics:        append([]string{}, repo.Topics...),
		Refs:          refs,
		Wiki:          hasWiki,
		Warnings:      warnings,
	}, nil
}

func exportToFile(filePath string, export func(out io.Writer) ([]string, error)) ([]string, error) {
	file, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to create %s: %w", filepath.Base(filePath), err)
	}

	warnings, exportErr := export(file)
	closeErr := file.Close()
	if exportErr != nil {
		return nil, exportErr
	}
	if closeErr != nil {
		return nil, fmt.Errorf("failed to write %s: %w", filepath.Base(filePath), closeErr)
	}

	return warnings, nil
}

func wikiCloneURL(cloneURL string) string {
	return strings.TrimSuffix(cloneURL, ".git") + ".wiki.git"
}

func failedParts(manifest Manifest) string {
	var names []string
	if manifest.TeamsError != "" {
		names = append(names, "teams")
	}
	for _, failure := range manifest.Failures {
		names = append(names, failure.Name)
	}
	return strings.Join(names, ", ")
}
