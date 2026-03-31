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
	if path == "" {
		return nil
	}

	rootCA, err := os.ReadFile(path)
	if err != nil {
		return errors.Join(errLoadServerCA, err)
	}

	if cfg.RootCAs == nil {
		cfg.RootCAs = x509.NewCertPool()
	}
	if !cfg.RootCAs.AppendCertsFromPEM(rootCA) {
		return errAppendCA
	}
	return nil
}

// certsValid checks whether a cert/key pair exists on disk and the
// certificate has not yet expired.
func certsValid(certPath, keyPath string) bool {
	_, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return false
	}

	pemData, err := os.ReadFile(certPath)
	if err != nil {
		return false
	}

	block, _ := pem.Decode(pemData)
	if block == nil {
		return false
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}

	return time.Now().Before(cert.NotAfter)
}

// generateCertificates creates a self-signed CA and server certificate pair
// in outDir and returns the paths to cert, CA, and key files. If valid
// certificates already exist the existing paths are returned without
// regenerating, so that clients that pinned the cert are not invalidated.
func generateCertificates(outDir string) (string, string, string, error) {
	caPath := filepath.Join(outDir, "ca.crt")
	certPath := filepath.Join(outDir, "cert.crt")
	keyPath := filepath.Join(outDir, "key.pem")

	if certsValid(certPath, keyPath) {
		return certPath, caPath, keyPath, nil
	}

	if err := os.MkdirAll(outDir, 0700); err != nil {
		return "", "", "", fmt.Errorf("creating cert directory: %w", err)
	}

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", "", fmt.Errorf("generating CA key: %w", err)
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
		return "", "", "", fmt.Errorf("creating CA certificate: %w", err)
	}

	var caCertPEM bytes.Buffer
	if err := pem.Encode(&caCertPEM, &pem.Block{Type: "CERTIFICATE", Bytes: caCertBytes}); err != nil {
		return "", "", "", fmt.Errorf("encoding CA cert PEM: %w", err)
	}

	serverKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", "", fmt.Errorf("generating server key: %w", err)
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
		return "", "", "", fmt.Errorf("creating server certificate: %w", err)
	}

	var serverCertPEM bytes.Buffer
	if err := pem.Encode(&serverCertPEM, &pem.Block{Type: "CERTIFICATE", Bytes: serverCertBytes}); err != nil {
		return "", "", "", fmt.Errorf("encoding server cert PEM: %w", err)
	}

	var serverKeyPEM bytes.Buffer
	if err := pem.Encode(&serverKeyPEM, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(serverKey)}); err != nil {
		return "", "", "", fmt.Errorf("encoding server key PEM: %w", err)
	}

	if err := os.WriteFile(caPath, caCertPEM.Bytes(), 0644); err != nil {
		return "", "", "", fmt.Errorf("writing CA cert: %w", err)
	}
	if err := os.WriteFile(certPath, serverCertPEM.Bytes(), 0644); err != nil {
		return "", "", "", fmt.Errorf("writing server cert: %w", err)
	}
	if err := os.WriteFile(keyPath, serverKeyPEM.Bytes(), 0600); err != nil {
		return "", "", "", fmt.Errorf("writing server key: %w", err)
	}

	return certPath, caPath, keyPath, nil
}
