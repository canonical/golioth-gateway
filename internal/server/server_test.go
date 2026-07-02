package server_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/canonical/connect-agent/internal/config"
	"github.com/canonical/connect-agent/internal/hooks"
	"github.com/canonical/connect-agent/internal/server"
)

func makeTestTLSConfig(t *testing.T) *tls.Config {
	t.Helper()
	caKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	caCert, _ := x509.ParseCertificate(caDER)

	srvKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"localhost"},
	}
	srvDER, _ := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)

	var certPEM, keyPEM bytes.Buffer
	_ = pem.Encode(&certPEM, &pem.Block{Type: "CERTIFICATE", Bytes: srvDER})
	_ = pem.Encode(&keyPEM, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(srvKey)})

	cert, err := tls.X509KeyPair(certPEM.Bytes(), keyPEM.Bytes())
	if err != nil {
		t.Fatalf("loading key pair: %v", err)
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}}
}

func baseCfg(t *testing.T) config.Config {
	t.Helper()
	return config.Config{
		Endpoint:       "mqtt://localhost:1883",
		SocketPath:     filepath.Join(t.TempDir(), "mqtt.sock"),
		LocalTLSConfig: makeTestTLSConfig(t),
		DeviceState: config.DeviceState{
			Serial: "serial", Model: "model", Brand: "brand",
			Macaroon: "test-macaroon-token",
		},
	}
}

func TestNew(t *testing.T) {
	tests := []struct {
		name    string
		modify  func(*config.Config)
		wantErr bool
	}{
		{"valid config", nil, false},
		{"bad socket dir", func(c *config.Config) {
			roDir := t.TempDir()
			os.Chmod(roDir, 0500) //nolint:errcheck
			c.SocketPath = filepath.Join(roDir, "sub", "mqtt.sock")
		}, true},
		{"invalid endpoint", func(c *config.Config) { c.Endpoint = "://bad" }, true},
		{"socket path too long", func(c *config.Config) {
			c.SocketPath = filepath.Join(t.TempDir(), strings.Repeat("x", 200)+".sock")
		}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseCfg(t)
			if tt.modify != nil {
				tt.modify(&cfg)
			}
			srv, err := server.New(cfg, slog.Default(), hooks.New())
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && srv == nil {
				t.Fatal("expected non-nil server")
			}
		})
	}
}
