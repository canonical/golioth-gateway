package config

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/caarlos0/env/v11"
)

var (
	errLoadCerts    = errors.New("could not load certificates")
	errLoadServerCA = errors.New("could not load server CA")
	errAppendCA     = errors.New("could not append root CA to TLS config")
)

// tlsConfig holds paths to TLS certificate files.
type tlsConfig struct {
	CertDir      string `env:"CERT_DIR"`
	CertFile     string `env:"CERT_FILE"      envDefault:""`
	KeyFile      string `env:"KEY_FILE"       envDefault:""`
	ServerCAFile string `env:"SERVER_CA_FILE" envDefault:""`
	ClientCAFile string `env:"CLIENT_CA_FILE" envDefault:""`
}

// defaultCertDir returns a writable directory for generated TLS certificates.
// Inside a snap, $SNAP_DATA is used; otherwise falls back to /etc/ssl/telemagent.
func defaultCertDir() string {
	if d := os.Getenv("SNAP_DATA"); d != "" {
		return filepath.Join(d, "tls")
	}
	return "/etc/ssl/telemagent"
}

// loadTLS parses TLS-related environment variables and returns a *tls.Config
// for the local MQTT server. When no cert/key pair is configured, self-signed
// certificates are generated automatically.
func loadTLS(opts env.Options) (*tls.Config, error) {
	var c tlsConfig
	if err := env.ParseWithOptions(&c, opts); err != nil {
		return nil, err
	}

	if c.CertFile == "" || c.KeyFile == "" || c.ServerCAFile == "" {
		certDir := cmp.Or(c.CertDir, defaultCertDir())

		certFile, caFile, keyFile, err := generateCertificates(certDir)
		if err != nil {
			return nil, fmt.Errorf("could not generate certificates: %w", err)
		}

		c.CertFile = certFile
		c.ServerCAFile = caFile
		c.KeyFile = keyFile
	}

	certificate, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return nil, errors.Join(errLoadCerts, err)
	}

	cfg := &tls.Config{
		Certificates: []tls.Certificate{certificate},
	}

	if err := appendRootCA(cfg, c.ServerCAFile); err != nil {
		return nil, err
	}

	return cfg, nil
}

// appendRootCA reads a PEM file and adds it to cfg.RootCAs. It is a no-op
// when path is empty.
func appendRootCA(cfg *tls.Config, path string) error {
	rootCA, err := loadCertFile(path)
	if err != nil {
		return errors.Join(errLoadServerCA, err)
	}
	if len(rootCA) == 0 {
		return nil
	}

	if cfg.RootCAs == nil {
		cfg.RootCAs = x509.NewCertPool()
	}
	if !cfg.RootCAs.AppendCertsFromPEM(rootCA) {
		return errAppendCA
	}
	return nil
}

// LoadClientTLS returns a TLS configuration for TLS clients (REST endpoints).
func LoadClientTLS(c *tlsConfig) (*tls.Config, error) {
	certPool := x509.NewCertPool()
	rootCA, err := loadCertFile(c.ServerCAFile)
	if err != nil {
		return nil, errors.Join(errLoadServerCA, err)
	}

	certPool.AppendCertsFromPEM(rootCA)
	return &tls.Config{
		RootCAs: certPool,
	}, nil
}

// SecurityStatus returns a human-readable TLS status string.
func SecurityStatus(c *tls.Config) string {
	if c == nil {
		return "no TLS"
	}
	if len(c.Certificates) == 0 {
		return "no server certificates"
	}
	return "TLS"
}

func loadCertFile(certFile string) ([]byte, error) {
	if certFile != "" {
		return os.ReadFile(certFile)
	}
	return []byte{}, nil
}

// generateCertificates creates a self-signed CA and server certificate pair
// in outDir and returns the paths to cert, CA, and key files.
func generateCertificates(outDir string) (certPath, caPath, keyPath string, err error) {
	if err = os.MkdirAll(outDir, 0700); err != nil {
		return
	}

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return
	}

	caTemplate := x509.Certificate{
		SerialNumber: big.NewInt(2025),
		Subject: pkix.Name{
			Organization: []string{"Local CA"},
			CommonName:   "Local MQTT Root CA",
		},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	caCertBytes, err := x509.CreateCertificate(rand.Reader, &caTemplate, &caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return
	}

	var caCertPEM bytes.Buffer
	if err = pem.Encode(&caCertPEM, &pem.Block{Type: "CERTIFICATE", Bytes: caCertBytes}); err != nil {
		return
	}

	serverKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return
	}

	serverTemplate := x509.Certificate{
		SerialNumber: big.NewInt(2048),
		Subject: pkix.Name{
			Organization: []string{"telemagent"},
			CommonName:   "localhost",
		},
		NotBefore:   time.Now(),
		NotAfter:    time.Now().AddDate(1, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"localhost"},
	}

	serverCertBytes, err := x509.CreateCertificate(rand.Reader, &serverTemplate, &caTemplate, &serverKey.PublicKey, caKey)
	if err != nil {
		return
	}

	var serverCertPEM bytes.Buffer
	if err = pem.Encode(&serverCertPEM, &pem.Block{Type: "CERTIFICATE", Bytes: serverCertBytes}); err != nil {
		return
	}

	var serverKeyPEM bytes.Buffer
	if err = pem.Encode(&serverKeyPEM, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(serverKey)}); err != nil {
		return
	}

	caPath = filepath.Join(outDir, "ca.crt")
	certPath = filepath.Join(outDir, "cert.crt")
	keyPath = filepath.Join(outDir, "key.pem")

	if err = os.WriteFile(caPath, caCertPEM.Bytes(), 0644); err != nil {
		return
	}
	if err = os.WriteFile(certPath, serverCertPEM.Bytes(), 0644); err != nil {
		return
	}
	if err = os.WriteFile(keyPath, serverKeyPEM.Bytes(), 0600); err != nil {
		return
	}

	return
}
