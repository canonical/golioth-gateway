// Package server initialises and runs the local mochi-mqtt broker used by
// telemagent. It wires the hook layer, TLS listener, and inline client
// together so that callers only need a config.Config and a logger.
package server

import (
	"fmt"
	"log/slog"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/canonical/telemagent/internal/config"
	"github.com/canonical/telemagent/internal/hooks"
)

// New creates a mochi-mqtt server, registers the telemagent hook, and adds
// a TLS-enabled TCP listener based on cfg.
func New(cfg config.Config, logger *slog.Logger) (*mochi.Server, error) {
	srv := mochi.New(&mochi.Options{
		Logger:       logger,
		InlineClient: true,
	})

	hook := new(hooks.Hook)
	opts := &hooks.HookOptions{
		Server: srv,
		Cfg:    cfg,
	}

	if err := srv.AddHook(hook, opts); err != nil {
		return nil, fmt.Errorf("could not add hook: %w", err)
	}

	tcp := listeners.NewTCP(listeners.Config{
		ID:        "t1",
		Address:   cfg.BrokerPort,
		TLSConfig: cfg.TLSConfig,
	})

	if err := srv.AddListener(tcp); err != nil {
		return nil, fmt.Errorf("could not add TCP listener: %w", err)
	}

	return srv, nil
}
