package config

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/caarlos0/env/v11"
)

// GatewayConfig holds all pouch-gateway runtime configuration. Values are read
// from environment variables prefixed with GATEWAY_.
type GatewayConfig struct {
	InsecureTLS          bool   `env:"INSECURE_TLS" envDefault:"false"`
	ServerAddress        string `env:"SERVER_ADDRESS"`
	ServerCertPath       string `env:"SERVER_CERT_PATH" envDefault:".g/server-cert"`
	ServerUplinkPath     string `env:"SERVER_UPLINK_PATH"`
	ServerDeviceCertPath string `env:"SERVER_DEVICE_CERT_PATH"`
	CertCacheTTLSeconds  int    `env:"CERT_CACHE_TTL_SECONDS" envDefault:"86400"`
	// Key is a base64-encoded PEM private key for upstream mTLS (GATEWAY_KEY_PEM_B64).
	Key *string `env:"KEY_PEM_B64"`
	// Cert is a base64-encoded PEM client certificate for upstream mTLS (GATEWAY_CRT_PEM_B64).
	Cert *string   `env:"CRT_PEM_B64"`
	BLE  BLEConfig `envPrefix:"BLE_"`
}

// BLEConfig holds BLE-specific gateway configuration. Values are read from
// environment variables prefixed with GATEWAY_BLE_.
type BLEConfig struct {
	TargetMACs  []string `env:"TARGET_MACS"`
	PasskeyMode string   `env:"PASSKEY_MODE" envDefault:"auto"`
}

// gatewayEnvPrefix is the environment variable prefix for all gateway settings.
const gatewayEnvPrefix = "GATEWAY_"

// LoadGateway reads pouch-gateway configuration from GATEWAY_-prefixed
// environment variables. It returns an error if parsing fails or a required
// value is missing.
func LoadGateway() (GatewayConfig, error) {
	var c GatewayConfig
	if err := env.ParseWithOptions(&c, env.Options{Prefix: gatewayEnvPrefix}); err != nil {
		return GatewayConfig{}, fmt.Errorf("parsing environment: %w", err)
	}
	if c.ServerAddress == "" {
		return GatewayConfig{}, errors.New("GATEWAY_SERVER_ADDRESS is required")
	}

	return c, nil
}

// MTLSCert builds the client certificate the gateway presents to the upstream
// server for mutual TLS. It returns (nil, nil) when neither GATEWAY_CRT_PEM_B64 nor
// GATEWAY_KEY_PEM_B64 is set (mTLS disabled), and an error if only one is set or the
// base64/PEM is malformed. Cert and Key are base64-encoded PEM.
func (c GatewayConfig) MTLSCert() (*tls.Certificate, error) {
	certSet := c.Cert != nil && *c.Cert != ""
	keySet := c.Key != nil && *c.Key != ""
	if !certSet && !keySet {
		return nil, nil
	}
	if !certSet {
		return nil, errors.New("missing GATEWAY_CRT_PEM_B64")
	}
	if !keySet {
		return nil, errors.New("missing GATEWAY_KEY_PEM_B64")
	}

	cert, err := base64.StdEncoding.DecodeString(*c.Cert)
	if err != nil {
		return nil, fmt.Errorf("failed decoding mTLS cert: %w", err)
	}

	key, err := base64.StdEncoding.DecodeString(*c.Key)
	if err != nil {
		return nil, fmt.Errorf("failed decoding mTLS key: %w", err)
	}

	kp, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, fmt.Errorf("failed generating mTLS keypair: %w", err)
	}

	return &kp, nil
}
