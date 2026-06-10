package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/caarlos0/env/v11"
)

// setupLoadTest creates a temp dir with a valid state.json and clears
// TLS env vars so that certs will be auto-generated. It returns the dir.
func setupLoadTest(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SNAP_DATA", dir)
	setStatePath(t, filepath.Join(dir, "state.json"))
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(validStateJSON), 0644) //nolint:errcheck

	t.Setenv("MQTT_CERT_FILE", "")
	t.Setenv("MQTT_KEY_FILE", "")
	t.Setenv("MQTT_SERVER_CA_FILE", "")
	return dir
}

func setStatePath(t *testing.T, path string) {
	t.Helper()
	old := defaultStatePath
	defaultStatePath = path
	t.Cleanup(func() { defaultStatePath = old })
}

func TestDefaultSocketPath(t *testing.T) {
	tests := []struct {
		name     string
		snapData string
		want     string
	}{
		{"uses SNAP_DATA", "/snap/data", "/snap/data/mqtt-socket/mqtt.sock"},
		{"falls back to default", "", "/run/connect-agent/mqtt.sock"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SNAP_DATA", tt.snapData)
			if got := defaultSocketPath(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDefaultCertDir(t *testing.T) {
	tests := []struct {
		name     string
		snapData string
		want     string
	}{
		{"uses SNAP_DATA", "/snap/data", "/snap/data/tls"},
		{"falls back to default", "", "/etc/ssl/connect-agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SNAP_DATA", tt.snapData)
			if got := defaultCertDir(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadTLS(t *testing.T) {
	t.Run("auto-generates certs", func(t *testing.T) {
		t.Setenv("SNAP_DATA", t.TempDir())
		t.Setenv("MQTT_CERT_FILE", "")
		t.Setenv("MQTT_KEY_FILE", "")
		t.Setenv("MQTT_SERVER_CA_FILE", "")

		cfg, err := loadTLS(env.Options{Prefix: envPrefix})
		if err != nil {
			t.Fatalf("loadTLS: %v", err)
		}
		if cfg == nil || len(cfg.Certificates) == 0 {
			t.Fatal("expected at least one certificate")
		}
	})

	t.Run("loads existing certs", func(t *testing.T) {
		dir := t.TempDir()
		certPath, caPath, keyPath, err := generateCertificates(dir)
		if err != nil {
			t.Fatalf("generateCertificates: %v", err)
		}
		t.Setenv("MQTT_CERT_FILE", certPath)
		t.Setenv("MQTT_KEY_FILE", keyPath)
		t.Setenv("MQTT_SERVER_CA_FILE", caPath)

		cfg, err := loadTLS(env.Options{Prefix: envPrefix})
		if err != nil {
			t.Fatalf("loadTLS: %v", err)
		}
		if len(cfg.Certificates) == 0 {
			t.Fatal("expected loaded certificate")
		}
	})

	t.Run("missing cert file errors", func(t *testing.T) {
		t.Setenv("MQTT_CERT_FILE", "/nonexistent/cert.crt")
		t.Setenv("MQTT_KEY_FILE", "/nonexistent/key.pem")
		t.Setenv("MQTT_SERVER_CA_FILE", "/nonexistent/ca.crt")

		if _, err := loadTLS(env.Options{Prefix: envPrefix}); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("bad ServerCA file", func(t *testing.T) {
		dir := t.TempDir()
		certPath, _, keyPath, err := generateCertificates(dir)
		if err != nil {
			t.Fatal(err)
		}
		badCA := filepath.Join(dir, "bad-ca.crt")
		os.WriteFile(badCA, []byte("not a PEM"), 0644) //nolint:errcheck

		t.Setenv("MQTT_CERT_FILE", certPath)
		t.Setenv("MQTT_KEY_FILE", keyPath)
		t.Setenv("MQTT_SERVER_CA_FILE", badCA)

		if _, err := loadTLS(env.Options{Prefix: envPrefix}); err == nil {
			t.Fatal("expected error for invalid ServerCA")
		}
	})
}

func TestLoad(t *testing.T) {
	t.Run("happy path", func(t *testing.T) {
		setupLoadTest(t)
		t.Setenv("MQTT_ENDPOINT", "mqtt://localhost:1883")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.DeviceState.Brand != "generic" {
			t.Fatalf("Brand = %q, want %q", cfg.DeviceState.Brand, "generic")
		}
		if cfg.LocalTLSConfig == nil {
			t.Fatal("expected LocalTLSConfig")
		}
		if cfg.Email != "generic" {
			t.Fatalf("Email = %q, want %q (falls back to brand)", cfg.Email, "generic")
		}
	})

	t.Run("email from env", func(t *testing.T) {
		setupLoadTest(t)
		t.Setenv("MQTT_EMAIL", "custom@example.com")

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Email != "custom@example.com" {
			t.Fatalf("Email = %q, want %q", cfg.Email, "custom@example.com")
		}
	})

	t.Run("persisted account ID", func(t *testing.T) {
		dir := setupLoadTest(t)
		os.WriteFile(filepath.Join(dir, "account-id"), []byte("acct-uuid"), 0600) //nolint:errcheck

		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.AccountID != "acct-uuid" {
			t.Fatalf("AccountID = %q, want %q", cfg.AccountID, "acct-uuid")
		}
	})

	t.Run("bad state file", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("SNAP_DATA", dir)
		setStatePath(t, filepath.Join(dir, "state.json"))
		os.WriteFile(filepath.Join(dir, "state.json"), []byte("invalid"), 0644) //nolint:errcheck

		if _, err := Load(); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("bad TLS", func(t *testing.T) {
		dir := setupLoadTest(t)

		roDir := filepath.Join(dir, "ro")
		os.MkdirAll(roDir, 0500) //nolint:errcheck
		t.Setenv("MQTT_CERT_DIR", filepath.Join(roDir, "certs"))

		if _, err := Load(); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("invalid QoS env", func(t *testing.T) {
		setupLoadTest(t)
		t.Setenv("MQTT_QOS", "not-a-number")

		if _, err := Load(); err == nil {
			t.Fatal("expected error for invalid QoS")
		}
	})

	t.Run("unreadable account-id", func(t *testing.T) {
		dir := setupLoadTest(t)
		os.WriteFile(filepath.Join(dir, "account-id"), []byte("id"), 0000) //nolint:errcheck

		if _, err := Load(); err == nil {
			t.Fatal("expected error for unreadable account-id")
		}
	})
}

func TestLoad_withStateFile(t *testing.T) {
	if _, err := os.Stat("/var/lib/snapd/state.json"); err == nil {
		t.Skip("skipping: real snapd state.json present")
	}

	dir := t.TempDir()
	t.Setenv("SNAP_DATA", dir)
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "state.json"), []byte(validStateJSON), 0644); err != nil {
		t.Fatal(err)
	}

	ds, err := readDeviceState(filepath.Join(stateDir, "state.json"))
	if err != nil {
		t.Fatalf("readDeviceState: %v", err)
	}
	if ds.Brand == "" {
		t.Fatal("expected non-empty brand")
	}
}
