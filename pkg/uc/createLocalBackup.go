package uc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type CreateLocalBackupUseCase interface {
	Do(ctx context.Context, organization string, backupPath string) (string, error)
}

type createLocalBackupUseCase struct {
	backupUseCase MirrorBackupUseCase
}

func NewCreateLocalBackupUseCase(backupUseCase MirrorBackupUseCase) CreateLocalBackupUseCase {
	return &createLocalBackupUseCase{backupUseCase: backupUseCase}
}

func (uc *createLocalBackupUseCase) Do(ctx context.Context, organization string, backupPath string) (string, error) {
	absolutePath, err := filepath.Abs(backupPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve %s: %w", backupPath, err)
	}

	inProgress, err := os.CreateTemp(filepath.Dir(absolutePath), ".rbk-archive-*.tmp")
	if err != nil {
		return "", fmt.Errorf("failed to create a temporary archive next to %s: %w", absolutePath, err)
	}

	backupErr := uc.backupUseCase.Do(ctx, organization, inProgress)
	if closeErr := inProgress.Close(); closeErr != nil {
		_ = os.Remove(inProgress.Name())
		return "", errors.Join(backupErr, fmt.Errorf("failed to write the archive: %w", closeErr))
	}

	if backupErr != nil && !errors.Is(backupErr, ErrPartialBackup) {
		_ = os.Remove(inProgress.Name())
		return "", backupErr
	}

	if err := os.Rename(inProgress.Name(), absolutePath); err != nil {
		_ = os.Remove(inProgress.Name())
		return "", fmt.Errorf("failed to move the archive to %s: %w", absolutePath, err)
	}

	return absolutePath, backupErr
}
