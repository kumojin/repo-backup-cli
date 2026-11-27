package cmd

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	appContext "github.com/kumojin/repo-backup-cli/context"
	"github.com/kumojin/repo-backup-cli/pkg/config"
	"github.com/kumojin/repo-backup-cli/pkg/ghgraphql"
	"github.com/kumojin/repo-backup-cli/pkg/github"
	"github.com/kumojin/repo-backup-cli/pkg/githubapp"
	"github.com/kumojin/repo-backup-cli/pkg/gitmirror"
	"github.com/kumojin/repo-backup-cli/pkg/logging"
	"github.com/kumojin/repo-backup-cli/pkg/metadata"
	"github.com/kumojin/repo-backup-cli/pkg/uc"

	"github.com/spf13/cobra"
)

func BackupCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Commands to backup repositories from an organization",
	}

	cmd.AddCommand(LocalBackupCommand())
	cmd.AddCommand(RemoteBackupCommand())

	return cmd
}

func LocalBackupCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "local",
		Short: "Backup repositories to local storage",
		RunE:  runLocalBackupCommand,
	}

	return cmd
}

func RemoteBackupCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remote",
		Short: "Backup repositories to remote storage",
		RunE:  runRemoteBackupCommand,
	}

	return cmd
}

func runLocalBackupCommand(_ *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	logger := logging.NewLogger(ctx).With(
		slog.String("backupType", "local"),
	)

	cfg, err := getConfig()
	if err != nil {
		logger.Error("could not get config", slog.Any("error", err))
		return err
	}

	logger = logger.With(slog.String("organization", cfg.Organization))

	mirrorBackupUseCase, err := getMirrorBackupUseCase(ctx, cfg)
	if err != nil {
		logger.Error("could not create backup use case", slog.Any("error", err))
		return err
	}

	usecase := uc.NewCreateLocalBackupUseCase(mirrorBackupUseCase)

	archivePath, err := usecase.Do(ctx, cfg.Organization, "archive.tar.gz")
	if errors.Is(err, uc.ErrPartialBackup) {
		logger.Error("backup completed with missing parts", slog.String("backupURL", archivePath), slog.Any("error", err))
		return err
	}
	if err != nil {
		logger.Error("could not create local backup", slog.Any("error", err))
		return err
	}

	logger.With(slog.String("backupURL", archivePath)).Info("backup completed successfully")

	return nil
}

func runRemoteBackupCommand(_ *cobra.Command, _ []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	logger := logging.NewLogger(ctx).With(
		slog.String("backupType", "remote"),
	)

	cfg, err := getConfig()
	if err != nil {
		logger.Error("could not get config", slog.Any("error", err))
		return err
	}

	logger = logger.With(slog.String("organization", cfg.Organization))

	return appContext.GetMonitor(cfg).Run(func() error {
		return backUpToRemoteStorage(ctx, cfg, logger)
	})
}

func backUpToRemoteStorage(ctx context.Context, cfg *config.Config, logger *slog.Logger) error {
	blobRepository, err := appContext.NewBlobRepository(cfg)
	if err != nil {
		logger.Error("could not get blob repository", slog.Any("error", err))
		return err
	}

	mirrorBackupUseCase, err := getMirrorBackupUseCase(ctx, cfg)
	if err != nil {
		logger.Error("could not create backup use case", slog.Any("error", err))
		return err
	}

	usecase := uc.NewCreateRemoteBackupUseCase(blobRepository, mirrorBackupUseCase)

	remoteUrl, err := usecase.Do(ctx, cfg.Organization)
	if errors.Is(err, uc.ErrPartialBackup) {
		logger.Error("backup completed with missing parts", slog.String("backupURL", remoteUrl), slog.Any("error", err))
		return err
	}
	if err != nil {
		logger.Error("could not create remote backup", slog.Any("error", err))
		return err
	}

	logger.With(
		slog.String("backupURL", remoteUrl),
	).Info("backup completed successfully")

	return nil
}

func getMirrorBackupUseCase(ctx context.Context, cfg *config.Config) (uc.MirrorBackupUseCase, error) {
	installation, err := appContext.GetGitHubInstallation(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return uc.NewMirrorBackupUseCase(
		uc.NewListPrivateReposUseCase(github.NewClient(installation.Client)),
		gitmirror.New(installation),
		metadata.NewExporter(ghgraphql.New(installation.HTTPClient(), ghgraphql.WithNonRetryableErrors(githubapp.ErrTokenUnavailable))),
	), nil
}
