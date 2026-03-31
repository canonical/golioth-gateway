package macaroon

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
	tmp := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(tmp, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	return tmp
}

func TestReadDeviceState(t *testing.T) {
	t.Run("valid state file", func(t *testing.T) {
		path := writeState(t, validStateJSON)

		ds, err := ReadDeviceState(path)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if ds.Macaroon != "test-macaroon-value" {
			t.Fatalf("expected test-macaroon-value, got %s", ds.Macaroon)
		}
		if ds.Brand != "generic" {
			t.Fatalf("expected brand generic, got %s", ds.Brand)
		}
		if ds.Model != "generic-classic" {
			t.Fatalf("expected model generic-classic, got %s", ds.Model)
		}
		if ds.Serial != "48e9e0a9" {
			t.Fatalf("expected serial 48e9e0a9, got %s", ds.Serial)
		}
	})

	t.Run("device ID format", func(t *testing.T) {
		path := writeState(t, validStateJSON)

		ds, err := ReadDeviceState(path)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := "48e9e0a9.generic-classic.generic"
		if got := ds.ID(); got != want {
			t.Fatalf("expected %s, got %s", want, got)
		}
	})

	t.Run("missing macaroon", func(t *testing.T) {
		content := `{"data": {"auth": {"device": {"brand":"a","model":"b","serial":"c"}}}}`
		path := writeState(t, content)

		_, err := ReadDeviceState(path)
		if err == nil {
			t.Fatal("expected error for missing macaroon")
		}
	})

	t.Run("incomplete identity", func(t *testing.T) {
		content := `{"data": {"auth": {"device": {"session-macaroon":"mac"}}}}`
		path := writeState(t, content)

		_, err := ReadDeviceState(path)
		if err == nil {
			t.Fatal("expected error for incomplete device identity")
		}
	})

	t.Run("missing file", func(t *testing.T) {
		_, err := ReadDeviceState("/nonexistent/state.json")
		if err == nil {
			t.Fatal("expected error for missing file")
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		path := writeState(t, "not json")

		_, err := ReadDeviceState(path)
		if err == nil {
			t.Fatal("expected error for invalid json")
		}
	})
}
