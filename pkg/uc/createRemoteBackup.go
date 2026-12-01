package uc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/kumojin/repo-backup-cli/pkg/storage"
)

const blobTimestampLayout = "2006-01-02T150405Z"

var getCurrentTime = time.Now

var errUploadStopped = errors.New("upload stopped before the archive was complete")

type CreateRemoteBackupUseCase interface {
	Do(ctx context.Context, organization string) (string, error)
}

type createRemoteBackupUseCase struct {
	blobRepository storage.BlobRepository
	backupUseCase  MirrorBackupUseCase
}

func NewCreateRemoteBackupUseCase(blobRepository storage.BlobRepository, backupUseCase MirrorBackupUseCase) CreateRemoteBackupUseCase {
	return &createRemoteBackupUseCase{blobRepository: blobRepository, backupUseCase: backupUseCase}
}

func (uc *createRemoteBackupUseCase) Do(ctx context.Context, organization string) (string, error) {
	blobName := fmt.Sprintf("%s-%s-backup.tar.gz", getCurrentTime().UTC().Format(blobTimestampLayout), organization)

	backupCtx, cancelBackup := context.WithCancel(ctx)
	defer cancelBackup()

	archiveReader, archiveWriter := io.Pipe()
	backupResult := make(chan error, 1)

	go func() {
		err := uc.backupUseCase.Do(backupCtx, organization, archiveWriter)
		if err != nil && !errors.Is(err, ErrPartialBackup) {
			_ = archiveWriter.CloseWithError(err)
		} else {
			_ = archiveWriter.Close()
		}
		backupResult <- err
	}()

	url, uploadErr := uc.blobRepository.Upload(ctx, blobName, archiveReader)
	_ = archiveReader.CloseWithError(errUploadStopped)
	if uploadErr != nil {
		cancelBackup()
	}
	backupErr := <-backupResult

	stoppedByTheFailedUpload := uploadErr != nil && ctx.Err() == nil && errors.Is(backupErr, context.Canceled)
	backupAborted := backupErr != nil && !errors.Is(backupErr, ErrPartialBackup) && !errors.Is(backupErr, errUploadStopped) && !stoppedByTheFailedUpload
	if backupAborted {
		return "", backupErr
	}
	if uploadErr != nil {
		return "", fmt.Errorf("failed to upload %s: %w", blobName, uploadErr)
	}

	return url, backupErr
}
