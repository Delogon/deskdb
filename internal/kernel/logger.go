package kernel

import (
	"fmt"
	"log/slog"
	"os"
)

// NewLogger returns the process-wide logger. Production logs one JSON object
// per line; development logs a format a human can read in a terminal.
func NewLogger(format, level string) (*slog.Logger, error) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		return nil, fmt.Errorf("log level %q: %w", level, err)
	}
	return slog.New(newHandler(format, lvl)), nil
}

func newHandler(format string, lvl slog.Level) slog.Handler {
	opts := &slog.HandlerOptions{Level: lvl}
	if format == "text" {
		return slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.NewJSONHandler(os.Stdout, opts)
}
