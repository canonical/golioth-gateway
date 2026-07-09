package config

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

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
		if cfg.BLE.PasskeyMode != "auto" {
			t.Fatalf("BLE.PasskeyMode = %q, want default %q", cfg.BLE.PasskeyMode, "auto")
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

func TestGatewayConfigMTLSCert(t *testing.T) {
	certB64, keyB64 := selfSignedPEM(t)
	ptr := func(s string) *string { return &s }

	testCases := []struct {
		name     string
		cert     *string
		key      *string
		wantErr  error
		wantCert bool
	}{
		{name: "both unset disables mTLS"},
		{name: "both empty disables mTLS", cert: ptr(""), key: ptr("")},
		{name: "only cert set is a misconfiguration", cert: ptr(certB64), wantErr: errors.New("missing GATEWAY_KEY_PEM_B64")},
		{name: "only key set is a misconfiguration", key: ptr(keyB64), wantErr: errors.New("missing GATEWAY_CRT_PEM_B64")},
		{name: "cert set with empty key is a misconfiguration", cert: ptr(certB64), key: ptr(""), wantErr: errors.New("missing GATEWAY_KEY_PEM_B64")},
		{name: "malformed base64 cert fails to decode", cert: ptr("not!base64!"), key: ptr(keyB64), wantErr: errors.New("failed decoding mTLS cert")},
		{name: "valid pair yields a certificate", cert: ptr(certB64), key: ptr(keyB64), wantCert: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GatewayConfig{Cert: tc.cert, Key: tc.key}.MTLSCert()

			if tc.wantErr != nil {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr.Error()) {
					t.Fatalf("MTLSCert() error = %v, want containing %v", err, tc.wantErr)
				}
				if got != nil {
					t.Fatalf("MTLSCert() = %v, want nil cert on error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("MTLSCert() unexpected error: %v", err)
			}
			if tc.wantCert && got == nil {
				t.Fatal("MTLSCert() = nil, want a certificate")
			}
			if !tc.wantCert && got != nil {
				t.Fatalf("MTLSCert() = %v, want nil (mTLS disabled)", got)
			}
		})
	}
}

// selfSignedPEM returns a base64-encoded PEM certificate and its matching
// private key, for exercising MTLSCert without touching disk.
func selfSignedPEM(t *testing.T) (certB64, keyB64 string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	return base64.StdEncoding.EncodeToString(certPEM), base64.StdEncoding.EncodeToString(keyPEM)
}
