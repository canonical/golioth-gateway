// Package config provides configuration loading for telemagent.
// Configuration is read from environment variables with the MQTT_ prefix.
package config

import (
	"cmp"
	"crypto/tls"
	"os"
	"path/filepath"

	"github.com/caarlos0/env/v11"
)

// Config holds all telemagent runtime configuration.
type Config struct {
	Endpoint    string `env:"ENDPOINT"     envDefault:"mqtt://localhost:1883"`
	SocketPath  string `env:"SOCKET_PATH"`
	Email       string `env:"EMAIL"`
	TLSConfig   *tls.Config
	DeviceState DeviceState

	// QoS is the MQTT quality-of-service level used when publishing and
	// subscribing on the remote broker. Valid values: 0, 1, 2.
	// Default is 1 (at-least-once), suitable for telemetry data.
	// Use 2 (exactly-once) for critical data where duplicates are unacceptable.
	QoS byte `env:"QOS" envDefault:"1"`
}

// envPrefix is the environment variable prefix for all telemagent settings.
const envPrefix = "MQTT_"

// defaultSocketPath returns the default Unix socket path.
// Inside a snap, $SNAP_DATA/mqtt-socket is used so the directory can be
// shared with other snaps via the content interface.
func defaultSocketPath() string {
	if d := os.Getenv("SNAP_DATA"); d != "" {
		return filepath.Join(d, "mqtt-socket", "mqtt.sock")
	}
	return "/run/telemagent/mqtt.sock"
}

// Load reads configuration from environment variables prefixed with MQTT_.
// When Email is empty, it falls back to the brand account from the device's
// state file. TLS certificates are loaded for the remote broker connection.
func Load() (Config, error) {
	opts := env.Options{Prefix: envPrefix}
	var c Config
	if err := env.ParseWithOptions(&c, opts); err != nil {
		return Config{}, err
	}

	device, err := readDeviceState("")
	if err != nil {
		return Config{}, err
	}
	c.DeviceState = device
	c.Email = cmp.Or(c.Email, device.Brand)
	c.SocketPath = cmp.Or(c.SocketPath, defaultSocketPath())

	tlsCfg, err := loadTLS(opts)
	if err != nil {
		return Config{}, err
	}

	c.TLSConfig = tlsCfg

	return c, nil
}
