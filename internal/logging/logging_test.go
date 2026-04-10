package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestLevelFromEnv(t *testing.T) {
	cases := []struct {
		env  string
		want slog.Level
	}{
		{"DEBUG", slog.LevelDebug},
		{"debug", slog.LevelDebug},
		{"WARN", slog.LevelWarn},
		{"warn", slog.LevelWarn},
		{"ERROR", slog.LevelError},
		{"error", slog.LevelError},
		{"INFO", slog.LevelInfo},
		{"", slog.LevelInfo},
		{"INVALID", slog.LevelInfo},
	}

	for _, tc := range cases {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tc.env)
			got := levelFromEnv()
			if got != tc.want {
				t.Fatalf("levelFromEnv() with LOG_LEVEL=%q: got %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

func TestReplaceAttr(t *testing.T) {
	t.Run("formats time key as RFC3339 string", func(t *testing.T) {
		now := time.Date(2025, 1, 2, 15, 4, 5, 0, time.UTC)
		attr := slog.Attr{Key: slog.TimeKey, Value: slog.TimeValue(now)}
		got := replaceAttr(nil, attr)
		want := now.Format(time.RFC3339)
		if got.Value.String() != want {
			t.Fatalf("got %q, want %q", got.Value.String(), want)
		}
	})

	t.Run("passes non-time attributes through unchanged", func(t *testing.T) {
		attr := slog.String("mykey", "myvalue")
		got := replaceAttr(nil, attr)
		if got.Key != "mykey" || got.Value.String() != "myvalue" {
			t.Fatalf("unexpected modification: key=%q value=%q", got.Key, got.Value.String())
		}
	})
}

func TestNew(t *testing.T) {
	t.Run("returns a non-nil logger", func(t *testing.T) {
		logger := New(&bytes.Buffer{})
		if logger == nil {
			t.Fatal("expected non-nil logger")
		}
	})

	t.Run("writes valid JSON with RFC3339 timestamp", func(t *testing.T) {
		var buf bytes.Buffer
		logger := New(&buf)
		logger.Info("hello world", "k", "v")

		var record map[string]any
		if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
			t.Fatalf("output is not valid JSON: %v\noutput: %s", err, buf.String())
		}

		if record["msg"] != "hello world" {
			t.Fatalf("unexpected msg: %v", record["msg"])
		}
		if record["level"] != "INFO" {
			t.Fatalf("unexpected level: %v", record["level"])
		}

		ts, ok := record["time"].(string)
		if !ok {
			t.Fatal("expected time to be a string")
		}
		if _, err := time.Parse(time.RFC3339, ts); err != nil {
			t.Fatalf("time %q is not RFC3339: %v", ts, err)
		}

		if !strings.Contains(buf.String(), `"k":"v"`) {
			t.Fatalf("expected key/value in output, got: %s", buf.String())
		}
	})

	t.Run("respects LOG_LEVEL env var", func(t *testing.T) {
		t.Setenv("LOG_LEVEL", "ERROR")
		var buf bytes.Buffer
		logger := New(&buf)
		logger.Info("should be suppressed")
		logger.Error("should appear")

		if strings.Contains(buf.String(), "should be suppressed") {
			t.Fatal("INFO message should be suppressed at ERROR level")
		}
		if !strings.Contains(buf.String(), "should appear") {
			t.Fatal("ERROR message should appear")
		}
	})
}
