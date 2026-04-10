package config

import (
	"os"
	"path/filepath"
	"testing"
)

// validStateJSON is a minimal state.json with all required fields.
const validStateJSON = `{
	"data": {
		"auth": {
			"device": {
				"brand": "generic",
				"model": "generic-classic",
				"serial": "48e9e0a9",
				"session-macaroon": "test-macaroon-value"
			}
		}
	}
}`

func writeState(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadDeviceState(t *testing.T) {
	t.Run("valid state file", func(t *testing.T) {
		ds, err := readDeviceState(writeState(t, validStateJSON))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		checks := []struct{ got, want, field string }{
			{ds.Macaroon, "test-macaroon-value", "Macaroon"},
			{ds.Brand, "generic", "Brand"},
			{ds.Model, "generic-classic", "Model"},
			{ds.Serial, "48e9e0a9", "Serial"},
			{ds.ID(), "48e9e0a9.generic-classic.generic", "ID()"},
		}
		for _, c := range checks {
			if c.got != c.want {
				t.Fatalf("%s: got %q, want %q", c.field, c.got, c.want)
			}
		}
	})

	errorCases := []struct {
		name    string
		content string
	}{
		{"missing macaroon", `{"data": {"auth": {"device": {"brand":"a","model":"b","serial":"c"}}}}`},
		{"incomplete identity", `{"data": {"auth": {"device": {"session-macaroon":"mac"}}}}`},
		{"invalid json", "not json"},
	}
	for _, tt := range errorCases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := readDeviceState(writeState(t, tt.content)); err == nil {
				t.Fatal("expected error")
			}
		})
	}

	t.Run("missing file", func(t *testing.T) {
		if _, err := readDeviceState("/nonexistent/state.json"); err == nil {
			t.Fatal("expected error")
		}
	})
}
