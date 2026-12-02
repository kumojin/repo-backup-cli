package logging

import (
	"io"
	"log/slog"
	"os"
)

func NewLogger() *slog.Logger {
	return newLogger(os.Stdout)
}

func newLogger(output io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(output, nil))
}
