package macaroon

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadDeviceSessionMacaroon(t *testing.T) {
	t.Run("valid state file", func(t *testing.T) {
		content := `{
			"data": {
				"auth": {
					"device": {
						"session-macaroon": "test-macaroon-value"
					}
				}
			}
		}`
		tmp := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(tmp, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}

		mac, err := ReadDeviceSessionMacaroon(tmp)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mac != "test-macaroon-value" {
			t.Fatalf("expected test-macaroon-value, got %s", mac)
		}
	})

	t.Run("missing macaroon", func(t *testing.T) {
		content := `{"data": {"auth": {"device": {}}}}`
		tmp := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(tmp, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}

		_, err := ReadDeviceSessionMacaroon(tmp)
		if err == nil {
			t.Fatal("expected error for missing macaroon")
		}
	})

	t.Run("missing file", func(t *testing.T) {
		_, err := ReadDeviceSessionMacaroon("/nonexistent/state.json")
		if err == nil {
			t.Fatal("expected error for missing file")
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		tmp := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(tmp, []byte("not json"), 0644); err != nil {
			t.Fatal(err)
		}

		_, err := ReadDeviceSessionMacaroon(tmp)
		if err == nil {
			t.Fatal("expected error for invalid json")
		}
	})
}
