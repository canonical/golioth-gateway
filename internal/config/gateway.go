package config

import (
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

	BLE BLEConfig `envPrefix:"BLE_"`
}

// BLEConfig holds BLE-specific gateway configuration. Values are read from
// environment variables prefixed with GATEWAY_BLE_.
type BLEConfig struct {
	TargetMACs  []string `env:"TARGET_MACS"`
	PasskeyMode string   `env:"PASSKEY_MODE" envDefault:"manual"`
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
