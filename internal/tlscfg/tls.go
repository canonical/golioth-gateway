// Package tlscfg provides TLS configuration loading for telemagent.
package tlscfg

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"

	"github.com/caarlos0/env/v11"
)

var (
	errLoadCerts    = errors.New("failed to load certificates")
	errLoadServerCA = errors.New("failed to load Server CA")
	errAppendCA     = errors.New("failed to append root ca tls.Config")
)

// Config holds paths to TLS certificate files.
type Config struct {
	CertFile     string `env:"CERT_FILE"      envDefault:""`
	KeyFile      string `env:"KEY_FILE"       envDefault:""`
	ServerCAFile string `env:"SERVER_CA_FILE" envDefault:""`
	ClientCAFile string `env:"CLIENT_CA_FILE" envDefault:""`
}

// NewConfig reads TLS config from environment variables with the given prefix.
func NewConfig(opts env.Options) (Config, error) {
	var c Config
	if err := env.ParseWithOptions(&c, opts); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Load returns a *tls.Config for TLS servers built from the certificate
// paths in c. Returns (nil, nil) when no cert/key pair is configured.
func Load(c *Config) (*tls.Config, error) {
	if c.CertFile == "" || c.KeyFile == "" {
		return nil, nil
	}

	certificate, err := tls.LoadX509KeyPair(c.CertFile, c.KeyFile)
	if err != nil {
		return nil, errors.Join(errLoadCerts, err)
	}

	tlsConfig := &tls.Config{
		Certificates: []tls.Certificate{certificate},
	}

	if err := appendRootCA(tlsConfig, c.ServerCAFile); err != nil {
		return nil, err
	}

	return tlsConfig, nil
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

// LoadClient returns a TLS configuration for TLS clients (REST endpoints).
func LoadClient(c *Config) (*tls.Config, error) {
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
