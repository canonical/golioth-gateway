// Package config provides configuration loading for telemagent.
// Configuration is read from environment variables with the MQTT_ prefix.
package config

import (
	"crypto/tls"

	"github.com/caarlos0/env/v11"

	"github.com/canonical/telemagent/internal/macaroon"
)

// Config holds all telemagent runtime configuration.
type Config struct {
	Endpoint    string `env:"ENDPOINT"    envDefault:"mqtt://localhost:1883"`
	BrokerPort  string `env:"BROKER_PORT" envDefault:":1884"`
	Email       string `env:"EMAIL"`
	TLSConfig   *tls.Config
	DeviceState macaroon.DeviceState

	// QoS is the MQTT quality-of-service level used when publishing and
	// subscribing on the remote broker. Valid values: 0, 1, 2.
	// Default is 1 (at-least-once), suitable for telemetry data.
	// Use 2 (exactly-once) for critical data where duplicates are unacceptable.
	QoS byte `env:"QOS" envDefault:"1"`
}

// envPrefix is the environment variable prefix for all telemagent settings.
const envPrefix = "MQTT_"

// Load reads configuration from environment variables prefixed with MQTT_.
// When Email is empty, it falls back to the brand account from the device's
// state file. TLS certificates are loaded from environment paths, or
// generated as self-signed if not configured.
func Load() (Config, error) {
	opts := env.Options{Prefix: envPrefix}
	var c Config
	if err := env.ParseWithOptions(&c, opts); err != nil {
		return Config{}, err
	}

	device, err := macaroon.ReadDeviceState("")
	if err != nil {
		return Config{}, err
	}
	c.DeviceState = device

	if c.Email == "" {
		c.Email = device.Brand
	}

	tlsCfg, err := loadTLS(opts)
	if err != nil {
		return Config{}, err
	}

	c.TLSConfig = tlsCfg

	return c, nil
}
