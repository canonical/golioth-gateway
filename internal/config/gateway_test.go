package config

import "testing"

func TestLoadGateway(t *testing.T) {
	t.Run("happy path with defaults", func(t *testing.T) {
		t.Setenv("GATEWAY_SERVER_ADDRESS", "https://upstream.example.com")

		cfg, err := LoadGateway()
		if err != nil {
			t.Fatalf("LoadGateway: %v", err)
		}
		if cfg.ServerAddress != "https://upstream.example.com" {
			t.Fatalf("ServerAddress = %q, want %q", cfg.ServerAddress, "https://upstream.example.com")
		}
		if cfg.ServerCertPath != ".g/server-cert" {
			t.Fatalf("ServerCertPath = %q, want default %q", cfg.ServerCertPath, ".g/server-cert")
		}
		if cfg.CertCacheTTLSeconds != 86400 {
			t.Fatalf("CertCacheTTLSeconds = %d, want default 86400", cfg.CertCacheTTLSeconds)
		}
		if cfg.InsecureTLS {
			t.Fatal("InsecureTLS = true, want default false")
		}
		if cfg.BLE.PasskeyMode != "manual" {
			t.Fatalf("BLE.PasskeyMode = %q, want default %q", cfg.BLE.PasskeyMode, "manual")
		}
	})

	t.Run("missing server address errors", func(t *testing.T) {
		t.Setenv("GATEWAY_SERVER_ADDRESS", "")

		if _, err := LoadGateway(); err == nil {
			t.Fatal("expected error when GATEWAY_SERVER_ADDRESS is unset")
		}
	})

	t.Run("BLE sub-prefix is parsed", func(t *testing.T) {
		t.Setenv("GATEWAY_SERVER_ADDRESS", "https://upstream.example.com")
		t.Setenv("GATEWAY_BLE_TARGET_MACS", "AA:BB:CC:DD:EE:FF,11:22:33:44:55:66")
		t.Setenv("GATEWAY_BLE_PASSKEY_MODE", "auto")

		cfg, err := LoadGateway()
		if err != nil {
			t.Fatalf("LoadGateway: %v", err)
		}
		if cfg.BLE.PasskeyMode != "auto" {
			t.Fatalf("BLE.PasskeyMode = %q, want %q", cfg.BLE.PasskeyMode, "auto")
		}
		if len(cfg.BLE.TargetMACs) != 2 {
			t.Fatalf("BLE.TargetMACs = %v, want 2 entries", cfg.BLE.TargetMACs)
		}
	})

	t.Run("invalid integer env errors", func(t *testing.T) {
		t.Setenv("GATEWAY_SERVER_ADDRESS", "https://upstream.example.com")
		t.Setenv("GATEWAY_CERT_CACHE_TTL_SECONDS", "not-a-number")

		if _, err := LoadGateway(); err == nil {
			t.Fatal("expected error for invalid GATEWAY_CERT_CACHE_TTL_SECONDS")
		}
	})
}
