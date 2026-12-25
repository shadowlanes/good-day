package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
)

// newLogger writes one JSON object per line, so that log viewers such as Dozzle can read the level.
func newLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, nil))
}

// logFailure logs at ERROR, or at WARN if the work was only cancelled: a deploy or a client
// that disconnects must not look like a fault.
func logFailure(message string, err error, args ...any) {
	level := slog.LevelError
	if errors.Is(err, context.Canceled) {
		level = slog.LevelWarn
	}
	slog.Log(context.Background(), level, message, append(args, "err", err)...)
}

func fatal(message string, args ...any) {
	slog.Error(message, args...)
	os.Exit(1)
}
