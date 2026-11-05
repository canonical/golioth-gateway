// Package logging provides a pre-configured structured JSON logger for
// golioth-gateway. Timestamps are formatted as RFC 3339.
package logging

import (
	"io"
	"log/slog"
	"os"
	"strings"
	"time"
)

// levelFromEnv reads the environment variable LOG_LEVEL and returns
// the corresponding slog.Level. Defaults to INFO if unset or unrecognised.
func levelFromEnv() slog.Level {
	switch strings.ToUpper(os.Getenv("LOG_LEVEL")) {
	case "DEBUG":
		return slog.LevelDebug
	case "WARN":
		return slog.LevelWarn
	case "ERROR":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// replaceAttr customises slog attribute formatting. Timestamps are
// converted to RFC 3339 strings.
func replaceAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey {
		a.Value = slog.StringValue(a.Value.Time().Format(time.RFC3339))
	}
	return a
}

// New returns a slog.Logger that writes JSON to w with RFC 3339 timestamps.
// The log level is read from the LOG_LEVEL environment variable.
func New(w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level:       levelFromEnv(),
		ReplaceAttr: replaceAttr,
	}

	return slog.New(slog.NewJSONHandler(w, opts))
}
