// Package config provides configuration loading for telemagent.
// Configuration is read from environment variables with the MQTT_ prefix.
package config

import (
	"crypto/tls"

	"github.com/caarlos0/env/v11"

	mptls "github.com/canonical/telemagent/internal/tlscfg"
)

// Config holds all telemagent runtime configuration.
type Config struct {
	Enabled    bool   `env:"ENABLED"     envDefault:"false"`
	Endpoint   string `env:"ENDPOINT"    envDefault:"mqtt://localhost:1883"`
	ServerPort int    `env:"PORT"        envDefault:"9090"`
	BrokerPort string `env:"BROKER_PORT" envDefault:":1884"`
	Email      string `env:"EMAIL"`
	TLSConfig  *tls.Config
}

// Load reads configuration from environment variables with the given prefix.
func Load(opts env.Options) (Config, error) {
	var c Config
	if err := env.ParseWithOptions(&c, opts); err != nil {
		return Config{}, err
	}

	tlsCfg, err := mptls.NewConfig(opts)
	if err != nil {
		return Config{}, err
	}

	c.TLSConfig, err = mptls.Load(&tlsCfg)
	if err != nil {
		return Config{}, err
	}

	return c, nil
}
