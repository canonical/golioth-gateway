// Package logging provides a pre-configured structured JSON logger for
// telemagent. Timestamps are formatted as RFC 3339.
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

// updateLoggerAttrs is used for initializing logger and modifying its default attributes.
func updateLoggerAttrs(groups []string, a slog.Attr) slog.Attr {
	// replace the time format to use RFC3339
	if a.Key == slog.TimeKey {
		t := a.Value.Time()
		a.Value = slog.StringValue(t.Format(time.RFC3339))
	}

	return a
}

// New returns a slog.Logger that writes JSON to w with RFC 3339 timestamps.
// The log level is read from the LOG_LEVEL environment variable.
func New(w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{
		Level:       levelFromEnv(),
		ReplaceAttr: updateLoggerAttrs,
	}

	return slog.New(slog.NewJSONHandler(w, opts))
}
