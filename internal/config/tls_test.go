package config

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCertsValid(t *testing.T) {
	dir := t.TempDir()
	certPath, _, keyPath, err := generateCertificates(dir)
	if err != nil {
		t.Fatalf("generateCertificates: %v", err)
	}

	tests := []struct {
		name string
		cert string
		key  string
		want bool
	}{
		{"valid certs", certPath, keyPath, true},
		{"missing files", "/nonexistent/cert.crt", "/nonexistent/key.pem", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := certsValid(tt.cert, tt.key); got != tt.want {
				t.Fatalf("certsValid = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("invalid PEM", func(t *testing.T) {
		d := t.TempDir()
		cert := filepath.Join(d, "cert.crt")
		key := filepath.Join(d, "key.pem")
		os.WriteFile(cert, []byte("not a pem"), 0600) //nolint:errcheck
		os.WriteFile(key, []byte("not a pem"), 0600)  //nolint:errcheck
		if certsValid(cert, key) {
			t.Fatal("expected false")
		}
	})

	t.Run("expired cert", func(t *testing.T) {
		dir := t.TempDir()
		certPath := filepath.Join(dir, "cert.crt")
		keyPath := filepath.Join(dir, "key.pem")

		key, _ := rsa.GenerateKey(rand.Reader, 2048)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "expired"},
			NotBefore:    time.Now().Add(-2 * time.Hour),
			NotAfter:     time.Now().Add(-1 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
		}
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		var certPEM, keyPEM bytes.Buffer
		pem.Encode(&certPEM, &pem.Block{Type: "CERTIFICATE", Bytes: der})                                 //nolint:errcheck
		pem.Encode(&keyPEM, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}) //nolint:errcheck
		os.WriteFile(certPath, certPEM.Bytes(), 0600)                                                     //nolint:errcheck
		os.WriteFile(keyPath, keyPEM.Bytes(), 0600)                                                       //nolint:errcheck

		if certsValid(certPath, keyPath) {
			t.Fatal("expected false for expired cert")
		}
	})
}

func TestGenerateCertificates(t *testing.T) {
	t.Run("creates valid files", func(t *testing.T) {
		dir := t.TempDir()
		certPath, caPath, keyPath, err := generateCertificates(dir)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for _, p := range []string{certPath, caPath, keyPath} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("expected file %s: %v", p, err)
			}
		}
		if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
			t.Fatalf("cert/key pair not loadable: %v", err)
		}
	})

	t.Run("reuses existing valid certs", func(t *testing.T) {
		dir := t.TempDir()
		certPath, _, _, err := generateCertificates(dir)
		if err != nil {
			t.Fatalf("first call: %v", err)
		}
		info1, _ := os.Stat(certPath)
		time.Sleep(10 * time.Millisecond)

		certPath2, _, _, err := generateCertificates(dir)
		if err != nil {
			t.Fatalf("second call: %v", err)
		}
		info2, _ := os.Stat(certPath2)
		if !info2.ModTime().Equal(info1.ModTime()) {
			t.Fatal("cert was regenerated; expected reuse")
		}
	})

	t.Run("unwritable output dir", func(t *testing.T) {
		roDir := t.TempDir()
		os.Chmod(roDir, 0500) //nolint:errcheck
		if _, _, _, err := generateCertificates(filepath.Join(roDir, "certs")); err == nil {
			t.Fatal("expected error when output dir cannot be created")
		}
	})
}

func TestAppendRootCA(t *testing.T) {
	t.Run("no-op for empty path", func(t *testing.T) {
		cfg := &tls.Config{}
		if err := appendRootCA(cfg, ""); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.RootCAs != nil {
			t.Fatal("expected nil RootCAs")
		}
	})

	t.Run("appends valid CA", func(t *testing.T) {
		dir := t.TempDir()
		_, caPath, _, err := generateCertificates(dir)
		if err != nil {
			t.Fatalf("generateCertificates: %v", err)
		}
		cfg := &tls.Config{}
		if err := appendRootCA(cfg, caPath); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.RootCAs == nil {
			t.Fatal("expected RootCAs to be set")
		}
	})

	t.Run("missing file errors", func(t *testing.T) {
		if err := appendRootCA(&tls.Config{}, "/nonexistent/ca.crt"); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("invalid PEM errors", func(t *testing.T) {
		d := t.TempDir()
		badCA := filepath.Join(d, "bad.crt")
		os.WriteFile(badCA, []byte("not a PEM"), 0644) //nolint:errcheck
		if err := appendRootCA(&tls.Config{}, badCA); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestClientTLS(t *testing.T) {
	t.Run("insecure skips verification", func(t *testing.T) {
		cfg, err := ClientTLS("", true)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !cfg.InsecureSkipVerify {
			t.Fatal("expected InsecureSkipVerify to be true")
		}
		if cfg.MinVersion != tls.VersionTLS12 {
			t.Fatalf("MinVersion = %x, want %x", cfg.MinVersion, tls.VersionTLS12)
		}
	})

	t.Run("no CA uses system roots only", func(t *testing.T) {
		cfg, err := ClientTLS("", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.InsecureSkipVerify {
			t.Fatal("expected InsecureSkipVerify to be false")
		}
		if cfg.RootCAs != nil {
			t.Fatal("expected nil RootCAs so the system trust store is used")
		}
	})

	t.Run("valid CA appends to root pool", func(t *testing.T) {
		dir := t.TempDir()
		_, caPath, _, err := generateCertificates(dir)
		if err != nil {
			t.Fatalf("generateCertificates: %v", err)
		}

		systemPool, _ := x509.SystemCertPool()

		cfg, err := ClientTLS(caPath, false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.RootCAs == nil {
			t.Fatal("expected RootCAs to be set")
		}
		if systemPool != nil && len(cfg.RootCAs.Subjects()) <= len(systemPool.Subjects()) { //nolint:staticcheck // comparing pool sizes
			t.Fatal("expected the extra CA to be appended to the system pool")
		}
	})

	t.Run("missing CA file errors", func(t *testing.T) {
		if _, err := ClientTLS("/nonexistent/ca.crt", false); err == nil {
			t.Fatal("expected error for missing CA file")
		}
	})

	t.Run("invalid CA file errors", func(t *testing.T) {
		d := t.TempDir()
		badCA := filepath.Join(d, "bad.crt")
		os.WriteFile(badCA, []byte("not a PEM"), 0644) //nolint:errcheck
		if _, err := ClientTLS(badCA, false); err == nil {
			t.Fatal("expected error for invalid CA file")
		}
	})
}
