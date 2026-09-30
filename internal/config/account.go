package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// defaultAccountIDPath returns the path where the TMS account ID is persisted.
// Inside a snap, $SNAP_DATA is used; otherwise falls back to /var/lib/connect-agent.
func defaultAccountIDPath() string {
	if d := os.Getenv("SNAP_DATA"); d != "" {
		return filepath.Join(d, "account-id")
	}
	return "/var/lib/connect-agent/account-id"
}

// readAccountID reads the persisted TMS account ID from disk.
// Returns an empty string (not an error) when the file does not exist yet.
func readAccountID(path string) (string, error) {
	if path == "" {
		path = defaultAccountIDPath()
	}

	data, err := os.ReadFile(path) // #nosec G304
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading account ID file: %w", err)
	}

	return strings.TrimSpace(string(data)), nil
}

// SaveAccountID persists the TMS account ID to disk so it survives restarts.
func SaveAccountID(id string) error {
	path := defaultAccountIDPath()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("creating account ID directory: %w", err)
	}

	if err := os.WriteFile(path, []byte(id), 0o600); err != nil {
		return fmt.Errorf("writing account ID file: %w", err)
	}

	return nil
}
