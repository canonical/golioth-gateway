package tmsclient_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/canonical/connect-agent/internal/config"
	"github.com/canonical/connect-agent/internal/tmsclient"
)

// --- RegisterDevice ---

func TestRegisterDevice(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		existingID string
		want       string
		wantErr    bool
	}{
		{"new device", http.StatusOK, `{"device-id":"d","account-id":"new-acct"}`, "", "new-acct", false},
		{"already registered", http.StatusConflict, `{"error":"already exists","device-id":"d","account-id":"conflict-acct"}`, "existing-acct", "conflict-acct", false},
		{"server error", http.StatusInternalServerError, `{"error":"db"}`, "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := tmsStatusServer(t, tt.status, tt.body)
			c := newTMS(t, srv.URL)
			got, err := c.RegisterDevice(context.Background(), slog.Default(), "mac", "e@x.com", tt.existingID)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// --- EnsureRegistered ---

func TestEnsureRegistered(t *testing.T) {
	t.Run("no URL skips registration", func(t *testing.T) {
		cfg := config.Config{AccountID: "existing-id"}
		got, err := tmsclient.EnsureRegistered(context.Background(), slog.Default(), cfg)
		if err != nil || got != "existing-id" {
			t.Fatalf("got %q, err %v", got, err)
		}
	})

	t.Run("new registration persists account ID", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("SNAP_DATA", dir)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			json.NewEncoder(w).Encode(tmsclient.RegistrationResponse{ //nolint:errcheck
				DeviceID: "d", AccountID: "fresh-account",
			})
		}))
		t.Cleanup(srv.Close)

		cfg := config.Config{
			TMSURL:      srv.URL,
			DeviceState: config.DeviceState{Macaroon: "mac", Serial: "s", Model: "m", Brand: "b"},
			Email:       "test@example.com",
		}
		got, err := tmsclient.EnsureRegistered(context.Background(), slog.Default(), cfg)
		if err != nil || got != "fresh-account" {
			t.Fatalf("got %q, err %v", got, err)
		}

		data, _ := os.ReadFile(filepath.Join(dir, "account-id"))
		if string(data) != "fresh-account" {
			t.Fatalf("persisted %q", string(data))
		}
	})

	t.Run("conflict returns account ID from TMS", func(t *testing.T) {
		srv := tmsStatusServer(t, http.StatusConflict, `{"error":"already exists","device-id":"d","account-id":"tms-acct"}`)
		cfg := config.Config{TMSURL: srv.URL, AccountID: "pre-existing", Email: "e@x.com"}
		got, err := tmsclient.EnsureRegistered(context.Background(), slog.Default(), cfg)
		if err != nil || got != "tms-acct" {
			t.Fatalf("got %q, err %v", got, err)
		}
	})

	t.Run("registration error", func(t *testing.T) {
		srv := tmsStatusServer(t, http.StatusInternalServerError, `{"error":"db"}`)
		cfg := config.Config{TMSURL: srv.URL, Email: "e@x.com"}
		if _, err := tmsclient.EnsureRegistered(context.Background(), slog.Default(), cfg); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("client creation error", func(t *testing.T) {
		d := t.TempDir()
		bad := filepath.Join(d, "bad.crt")
		os.WriteFile(bad, []byte("not pem"), 0600) //nolint:errcheck
		cfg := config.Config{TMSURL: "https://localhost", TMSCAFile: bad}
		if _, err := tmsclient.EnsureRegistered(context.Background(), slog.Default(), cfg); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("persist failure logs warning but returns ID", func(t *testing.T) {
		roDir := filepath.Join(t.TempDir(), "ro")
		os.MkdirAll(roDir, 0500) //nolint:errcheck
		t.Setenv("SNAP_DATA", roDir)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			json.NewEncoder(w).Encode(tmsclient.RegistrationResponse{DeviceID: "d", AccountID: "new"}) //nolint:errcheck
		}))
		t.Cleanup(srv.Close)

		cfg := config.Config{TMSURL: srv.URL, AccountID: "old", Email: "e@x.com"}
		got, err := tmsclient.EnsureRegistered(context.Background(), slog.Default(), cfg)
		if err != nil || got != "new" {
			t.Fatalf("got %q, err %v", got, err)
		}
	})
}
