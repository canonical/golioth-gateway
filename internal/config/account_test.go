package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultAccountIDPath(t *testing.T) {
	tests := []struct {
		name     string
		snapData string
		want     string
	}{
		{"uses SNAP_DATA", "/snap/data", "/snap/data/account-id"},
		{"falls back to default", "", "/var/lib/connect-agent/account-id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SNAP_DATA", tt.snapData)
			if got := defaultAccountIDPath(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReadAccountID(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"exact content", "test-account-id", "test-account-id"},
		{"trims whitespace", "  trimmed-id  \n", "trimmed-id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "account-id")
			if err := os.WriteFile(path, []byte(tt.content), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := readAccountID(path)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("missing file returns empty", func(t *testing.T) {
		got, err := readAccountID(filepath.Join(t.TempDir(), "nonexistent"))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "" {
			t.Fatalf("expected empty, got %q", got)
		}
	})

	t.Run("default path with empty arg", func(t *testing.T) {
		t.Setenv("SNAP_DATA", t.TempDir())
		got, err := readAccountID("")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "" {
			t.Fatalf("expected empty, got %q", got)
		}
	})

	t.Run("unreadable file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "account-id")
		os.WriteFile(path, []byte("id"), 0000) //nolint:errcheck
		if _, err := readAccountID(path); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestSaveAccountID(t *testing.T) {
	t.Run("round-trip", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("SNAP_DATA", dir)

		if err := SaveAccountID("round-trip-id"); err != nil {
			t.Fatalf("SaveAccountID: %v", err)
		}
		got, err := readAccountID(filepath.Join(dir, "account-id"))
		if err != nil {
			t.Fatalf("readAccountID: %v", err)
		}
		if got != "round-trip-id" {
			t.Fatalf("got %q, want %q", got, "round-trip-id")
		}
	})

	t.Run("creates intermediate dirs", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("SNAP_DATA", filepath.Join(dir, "nested", "dir"))

		if err := SaveAccountID("nested-id"); err != nil {
			t.Fatalf("SaveAccountID: %v", err)
		}
		got, err := readAccountID(filepath.Join(dir, "nested", "dir", "account-id"))
		if err != nil {
			t.Fatalf("readAccountID: %v", err)
		}
		if got != "nested-id" {
			t.Fatalf("got %q, want %q", got, "nested-id")
		}
	})

	t.Run("write error on read-only dir", func(t *testing.T) {
		roDir := filepath.Join(t.TempDir(), "readonly")
		if err := os.MkdirAll(roDir, 0500); err != nil {
			t.Fatal(err)
		}
		t.Setenv("SNAP_DATA", roDir)

		if err := SaveAccountID("some-id"); err == nil {
			t.Fatal("expected error when writing to read-only directory")
		}
	})

	t.Run("MkdirAll error", func(t *testing.T) {
		roDir := t.TempDir()
		os.Chmod(roDir, 0500) //nolint:errcheck
		t.Setenv("SNAP_DATA", filepath.Join(roDir, "nested"))

		if err := SaveAccountID("some-id"); err == nil {
			t.Fatal("expected error when parent dir is read-only")
		}
	})
}
