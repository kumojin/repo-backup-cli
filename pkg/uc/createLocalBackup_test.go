package uc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateLocalBackupUseCase_WritesTheArchiveReadableOnlyByItsOwner(t *testing.T) {
	backupPath := filepath.Join(t.TempDir(), "archive.tar.gz")

	result, err := NewCreateLocalBackupUseCase(&fakeMirrorBackup{content: "archive bytes"}).
		Do(context.Background(), "kumojin", backupPath)

	require.NoError(t, err)
	assert.Equal(t, backupPath, result)
	content, err := os.ReadFile(backupPath)
	require.NoError(t, err)
	assert.Equal(t, "archive bytes", string(content))
	info, err := os.Stat(backupPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestCreateLocalBackupUseCase_ReturnsAnAbsolutePath(t *testing.T) {
	t.Chdir(t.TempDir())

	result, err := NewCreateLocalBackupUseCase(&fakeMirrorBackup{content: "archive bytes"}).
		Do(context.Background(), "kumojin", "archive.tar.gz")

	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(result), result)
}

func TestCreateLocalBackupUseCase_KeepsThePreviousArchiveWhenTheBackupAborts(t *testing.T) {
	dir := t.TempDir()
	backupPath := filepath.Join(dir, "archive.tar.gz")
	require.NoError(t, os.WriteFile(backupPath, []byte("last good archive"), 0o600))
	backupAborted := errors.New("installation token unavailable")

	_, err := NewCreateLocalBackupUseCase(&fakeMirrorBackup{content: "truncated archive", result: backupAborted}).
		Do(context.Background(), "kumojin", backupPath)

	assert.ErrorIs(t, err, backupAborted)
	content, readErr := os.ReadFile(backupPath)
	require.NoError(t, readErr)
	assert.Equal(t, "last good archive", string(content))
	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	assert.Len(t, entries, 1)
}

func TestCreateLocalBackupUseCase_KeepsAPartialArchiveAndReportsIt(t *testing.T) {
	backupPath := filepath.Join(t.TempDir(), "archive.tar.gz")

	result, err := NewCreateLocalBackupUseCase(&fakeMirrorBackup{content: "archive without api", result: ErrPartialBackup}).
		Do(context.Background(), "kumojin", backupPath)

	assert.ErrorIs(t, err, ErrPartialBackup)
	assert.Equal(t, backupPath, result)
	content, readErr := os.ReadFile(backupPath)
	require.NoError(t, readErr)
	assert.Equal(t, "archive without api", string(content))
}
