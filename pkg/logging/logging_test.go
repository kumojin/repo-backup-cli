package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoggerWritesOneJSONLinePerRecordWithItsAttributes(t *testing.T) {
	var output bytes.Buffer
	logger := newLogger(&output).With(slog.String("backupType", "remote"))

	logger.Info("backup completed successfully", slog.String("organization", "kumojin"))
	logger.Error("could not get config", slog.String("error", "boom"))

	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	require.Len(t, lines, 2)

	var first, second map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &first))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &second))

	assert.Equal(t, "INFO", first["level"])
	assert.Equal(t, "backup completed successfully", first["msg"])
	assert.Equal(t, "remote", first["backupType"])
	assert.Equal(t, "kumojin", first["organization"])

	assert.Equal(t, "ERROR", second["level"])
	assert.Equal(t, "could not get config", second["msg"])
	assert.Equal(t, "boom", second["error"])
}
