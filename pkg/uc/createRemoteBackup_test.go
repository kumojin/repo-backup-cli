package uc

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const backupBlobURL = "https://example.blob.core.windows.net/backup/2026-11-29T045959Z-example-backup.tar.gz"

func freezeClockAt(t *testing.T, now time.Time) {
	t.Helper()
	previousClock := getCurrentTime
	getCurrentTime = func() time.Time { return now }
	t.Cleanup(func() { getCurrentTime = previousClock })
}

func uploadReadingEverything(uploaded *string, readErr *error) fakeBlobRepository {
	return fakeBlobRepository{upload: func(_ string, in io.Reader) (string, error) {
		content, err := io.ReadAll(in)
		*uploaded, *readErr = string(content), err
		if err != nil {
			return "", err
		}
		return backupBlobURL, nil
	}}
}

func TestCreateRemoteBackupUseCase_UploadsTheArchiveUnderTheUTCStartTimeOfTheRun(t *testing.T) {
	freezeClockAt(t, time.Date(2026, 11, 28, 23, 59, 59, 0, time.FixedZone("EST", -5*3600)))
	var blobName, uploaded string
	blobs := fakeBlobRepository{upload: func(name string, in io.Reader) (string, error) {
		content, err := io.ReadAll(in)
		blobName, uploaded = name, string(content)
		return backupBlobURL, err
	}}

	url, err := NewCreateRemoteBackupUseCase(blobs, &fakeMirrorBackup{content: "archive bytes"}).Do(context.Background(), "kumojin")

	require.NoError(t, err)
	assert.Equal(t, "2026-11-29T045959Z-kumojin-backup.tar.gz", blobName)
	assert.Equal(t, "archive bytes", uploaded)
	assert.Equal(t, backupBlobURL, url)
}

func TestCreateRemoteBackupUseCase_MakesTheUploadFailWhenTheBackupAborts(t *testing.T) {
	backupAborted := errors.New("installation token unavailable")
	var uploaded string
	var uploadReadErr error

	url, err := NewCreateRemoteBackupUseCase(
		uploadReadingEverything(&uploaded, &uploadReadErr),
		&fakeMirrorBackup{content: "truncated archive", result: backupAborted},
	).Do(context.Background(), "kumojin")

	assert.ErrorIs(t, uploadReadErr, backupAborted)
	assert.ErrorIs(t, err, backupAborted)
	assert.Empty(t, url)
}

func TestCreateRemoteBackupUseCase_KeepsAPartialBackupAndReportsIt(t *testing.T) {
	var uploaded string
	var uploadReadErr error

	url, err := NewCreateRemoteBackupUseCase(
		uploadReadingEverything(&uploaded, &uploadReadErr),
		&fakeMirrorBackup{content: "archive without api", result: ErrPartialBackup},
	).Do(context.Background(), "kumojin")

	assert.ErrorIs(t, err, ErrPartialBackup)
	assert.NoError(t, uploadReadErr)
	assert.Equal(t, backupBlobURL, url)
}

func TestCreateRemoteBackupUseCase_ReportsTheUploadFailureOfAPartialBackup(t *testing.T) {
	uploadFailed := errors.New("storage account unreachable")
	blobs := fakeBlobRepository{upload: func(_ string, in io.Reader) (string, error) {
		_, _ = io.ReadAll(in)
		return "", uploadFailed
	}}

	url, err := NewCreateRemoteBackupUseCase(blobs, &fakeMirrorBackup{content: "archive", result: ErrPartialBackup}).
		Do(context.Background(), "kumojin")

	assert.ErrorIs(t, err, uploadFailed)
	assert.Empty(t, url)
}

func TestCreateRemoteBackupUseCase_CancelsTheBackupWhenTheUploadGivesUp(t *testing.T) {
	uploadFailed := errors.New("storage account unreachable")
	blobs := fakeBlobRepository{upload: func(string, io.Reader) (string, error) { return "", uploadFailed }}
	backup := &fakeMirrorBackup{content: strings.Repeat("x", 1<<20)}

	done := make(chan error, 1)
	go func() {
		_, err := NewCreateRemoteBackupUseCase(blobs, backup).Do(context.Background(), "kumojin")
		done <- err
	}()

	select {
	case err := <-done:
		assert.ErrorIs(t, err, uploadFailed)
		assert.True(t, backup.cancelledSeen)
	case <-time.After(5 * time.Second):
		t.Fatal("the backup kept running after the upload gave up")
	}
}

func TestCreateRemoteBackupUseCase_ReportsTheStorageErrorWhenTheUploadGivesUpFirst(t *testing.T) {
	uploadFailed := errors.New("storage account unreachable")
	blobs := fakeBlobRepository{upload: func(string, io.Reader) (string, error) { return "", uploadFailed }}
	backup := &fakeMirrorBackup{content: strings.Repeat("x", 1<<20), returnsTheContextOnAbort: true}

	_, err := NewCreateRemoteBackupUseCase(blobs, backup).Do(context.Background(), "kumojin")

	assert.ErrorIs(t, err, uploadFailed)
	assert.NotErrorIs(t, err, context.Canceled)
}
