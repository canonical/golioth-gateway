// Package config provides configuration loading for connect-agent.
// Configuration is read from environment variables with the MQTT_ prefix.
package config

import (
	"cmp"
	"crypto/tls"
	"os"
	"path/filepath"
	"time"

	"github.com/caarlos0/env/v11"
)

// Config holds all connect-agent runtime configuration.
type Config struct {
	Endpoint   string `env:"ENDPOINT"     envDefault:"mqtt://localhost:1883"`
	SocketPath string `env:"SOCKET_PATH"`
	Email      string `env:"EMAIL"`

	// LocalTLSConfig is used by the local MQTT server presented to on-device
	// snaps. It carries the agent's self-signed server certificate.
	LocalTLSConfig *tls.Config

	// BrokerTLSConfig is used for the outbound connection to the remote
	// MQTT broker. Unlike LocalTLSConfig it verifies the broker against the
	// system trust store (optionally augmented by BrokerCAFile), since the
	// broker's certificate is issued by a real CA rather than the agent's
	// self-signed CA.
	BrokerTLSConfig *tls.Config

	DeviceState DeviceState

	// AccountID is the UUID assigned by the TMS to the user account this
	// device is registered under. It is used as the top-level namespace
	// segment in global MQTT topic paths. Populated from disk on startup
	// (written after the first successful device registration).
	AccountID string

	// TMSURL is the base URL of the Telemetry Management Service used
	// for device registration (e.g. "https://tms.example.com").
	TMSURL string `env:"TMS_URL"`

	// TMSCAFile is the path to a CA certificate file used to verify the
	// TMS server's TLS certificate. When empty, the system trust store is
	// used.
	TMSCAFile string `env:"TMS_CA_FILE"`

	// TMSInsecure disables TLS certificate verification for the TMS
	// connection. Only use this for development and staging environments.
	TMSInsecure bool `env:"TMS_INSECURE" envDefault:"false"`

	// BrokerCAFile is the path to a CA certificate file used to verify the
	// remote MQTT broker's TLS certificate. When empty, the system trust
	// store is used.
	BrokerCAFile string `env:"BROKER_CA_FILE"`

	// BrokerInsecure disables TLS certificate verification for the remote
	// MQTT broker connection. Only use this for development and staging
	// environments.
	BrokerInsecure bool `env:"BROKER_INSECURE" envDefault:"false"`

	// QoS is the MQTT quality-of-service level used when publishing and
	// subscribing on the remote broker. Valid values: 0, 1, 2.
	// Default is 1 (at-least-once), suitable for telemetry data.
	// Use 2 (exactly-once) for critical data where duplicates are unacceptable.
	QoS byte `env:"QOS" envDefault:"1"`

	// HTTPEnabled controls whether the local HTTP endpoint is started. The
	// endpoint lets non-MQTT snaps issue synchronous request/response calls
	// that are bridged to the remote broker.
	HTTPEnabled bool `env:"HTTP_ENABLED" envDefault:"true"`

	// HTTPPort is the loopback TCP port the HTTP endpoint listens on.
	HTTPPort int `env:"HTTP_PORT" envDefault:"8080"`

	// HTTPRequestTimeout bounds how long an HTTP request waits for the
	// correlated MQTT response before returning 504.
	HTTPRequestTimeout time.Duration `env:"HTTP_REQUEST_TIMEOUT" envDefault:"30s"`
}

// envPrefix is the environment variable prefix for all connect-agent settings.
const envPrefix = "MQTT_"

// defaultSocketPath returns the default Unix socket path.
// Inside a snap, $SNAP_DATA/mqtt-socket is used so the directory can be
// shared with other snaps via the content interface.
func defaultSocketPath() string {
	if d := os.Getenv("SNAP_DATA"); d != "" {
		return filepath.Join(d, "mqtt-socket", "mqtt.sock")
	}
	return "/run/connect-agent/mqtt.sock"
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

	accountID, err := readAccountID("")
	if err != nil {
		return Config{}, err
	}
	c.AccountID = accountID

	tlsCfg, err := loadTLS(opts)
	if err != nil {
		return Config{}, err
	}

	c.LocalTLSConfig = tlsCfg

	brokerTLS, err := ClientTLS(c.BrokerCAFile, c.BrokerInsecure)
	if err != nil {
		return Config{}, err
	}
	c.BrokerTLSConfig = brokerTLS

	return c, nil
}
