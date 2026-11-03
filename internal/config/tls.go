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
	errLoadCerts     = errors.New("could not load certificates")
	errLoadServerCA  = errors.New("could not load server CA")
	errAppendCA      = errors.New("could not append root CA to TLS config")
	errReadClientCA  = errors.New("could not read client CA file")
	errParseClientCA = errors.New("client CA file contains no valid certificates")
)

// tlsConfig holds paths to TLS certificate files.
type tlsConfig struct {
	CertDir      string `env:"CERT_DIR"`
	CertFile     string `env:"CERT_FILE"      envDefault:""`
	KeyFile      string `env:"KEY_FILE"       envDefault:""`
	ServerCAFile string `env:"SERVER_CA_FILE" envDefault:""`
}

// defaultCertDir returns a writable directory for generated TLS certificates.
// Inside a snap, $SNAP_DATA is used; otherwise falls back to /etc/ssl/connect-agent.
func defaultCertDir() string {
	if d := os.Getenv("SNAP_DATA"); d != "" {
		return filepath.Join(d, "tls")
	}
	return "/etc/ssl/connect-agent"
}

// needsCertGeneration reports whether any of the TLS file paths are unset,
// meaning self-signed certificates must be generated.
func (c *tlsConfig) needsCertGeneration() bool {
	return c.CertFile == "" || c.KeyFile == "" || c.ServerCAFile == ""
}

// loadTLS parses TLS-related environment variables and returns a *tls.Config
// for the local MQTT server. When no cert/key pair is configured, self-signed
// certificates are generated automatically.
func loadTLS(opts env.Options) (*tls.Config, error) {
	var c tlsConfig
	if err := env.ParseWithOptions(&c, opts); err != nil {
		return nil, err
	}

	if c.needsCertGeneration() {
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

// ClientTLS builds a *tls.Config for outbound TLS client connections, used
// both for the remote MQTT broker and the TMS. It verifies the server against
// the system trust store. When caFile is set, that CA is added to the pool
// (e.g. for a self-signed deployment). When insecure is true, certificate
// verification is disabled entirely — use only for development and staging.
func ClientTLS(caFile string, insecure bool) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}

	if insecure {
		cfg.InsecureSkipVerify = true // #nosec G402 -- user-requested for development and staging
		return cfg, nil
	}

	if caFile == "" {
		return cfg, nil
	}

	caPEM, err := os.ReadFile(caFile) // #nosec G304
	if err != nil {
		return nil, fmt.Errorf("%w %q: %w", errReadClientCA, caFile, err)
	}

	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}

	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("%w: %q", errParseClientCA, caFile)
	}
	cfg.RootCAs = pool

	return cfg, nil
}

// appendRootCA reads a PEM file and adds it to cfg.RootCAs. It is a no-op
// when path is empty.
func appendRootCA(cfg *tls.Config, path string) error {
	if path == "" {
		return nil
	}

	rootCA, err := os.ReadFile(path) // #nosec G304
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

	pemData, err := os.ReadFile(certPath) // #nosec G304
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

// caBundle holds the CA private key and certificate data needed to sign
// server certificates.
type caBundle struct {
	key      *rsa.PrivateKey
	template x509.Certificate
	pem      []byte
}

// generateCACert creates a self-signed CA key and certificate.
func generateCACert() (*caBundle, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generating CA key: %w", err)
	}

	template := x509.Certificate{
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

	certBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("creating CA certificate: %w", err)
	}

	var pemBuf bytes.Buffer
	if err := pem.Encode(&pemBuf, &pem.Block{Type: "CERTIFICATE", Bytes: certBytes}); err != nil {
		return nil, fmt.Errorf("encoding CA cert PEM: %w", err)
	}

	return &caBundle{key: key, template: template, pem: pemBuf.Bytes()}, nil
}

// generateServerCert creates a server certificate signed by the given CA.
func generateServerCert(ca *caBundle) (certPEM, keyPEM []byte, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("generating server key: %w", err)
	}

	template := x509.Certificate{
		SerialNumber: big.NewInt(2048),
		Subject: pkix.Name{
			Organization: []string{"connect-agent"},
			CommonName:   "localhost",
		},
		NotBefore:   time.Now(),
		NotAfter:    time.Now().AddDate(1, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"localhost"},
	}

	certBytes, err := x509.CreateCertificate(rand.Reader, &template, &ca.template, &key.PublicKey, ca.key)
	if err != nil {
		return nil, nil, fmt.Errorf("creating server certificate: %w", err)
	}

	var certBuf bytes.Buffer
	if err := pem.Encode(&certBuf, &pem.Block{Type: "CERTIFICATE", Bytes: certBytes}); err != nil {
		return nil, nil, fmt.Errorf("encoding server cert PEM: %w", err)
	}

	var keyBuf bytes.Buffer
	if err := pem.Encode(&keyBuf, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}); err != nil {
		return nil, nil, fmt.Errorf("encoding server key PEM: %w", err)
	}

	return certBuf.Bytes(), keyBuf.Bytes(), nil
}

// writeCertFiles writes the CA, server cert, and server key PEM data to disk.
func writeCertFiles(caPath, certPath, keyPath string, caPEM, certPEM, keyPEM []byte) error {
	if err := os.WriteFile(caPath, caPEM, 0600); err != nil {
		return fmt.Errorf("writing CA cert: %w", err)
	}
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		return fmt.Errorf("writing server cert: %w", err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		return fmt.Errorf("writing server key: %w", err)
	}
	return nil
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

	ca, err := generateCACert()
	if err != nil {
		return "", "", "", err
	}

	certPEM, keyPEM, err := generateServerCert(ca)
	if err != nil {
		return "", "", "", err
	}

	if err := writeCertFiles(caPath, certPath, keyPath, ca.pem, certPEM, keyPEM); err != nil {
		return "", "", "", err
	}

	return certPath, caPath, keyPath, nil
}
