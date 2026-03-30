// Package main is the entry point for the telemagent snap daemon.
//
// Telemagent is a telemetry agent that runs as an MQTT bridge between local
// snaps and a remote MQTT broker. It authenticates to the remote broker using
// the device session macaroon read from snapd's state.json file.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/canonical/telemagent/internal/config"
	"github.com/canonical/telemagent/internal/logging"
	"github.com/canonical/telemagent/internal/server"
)

func main() {
	ctx := context.Background()
	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, w io.Writer) error {
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt)
	defer cancel()

	logger := logging.New(w)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("could not load configuration: %w", err)
	}

	srv, err := server.New(cfg, logger)
	if err != nil {
		return fmt.Errorf("could not initialize server: %w", err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve()
	}()

	logger.Info("telemagent started",
		"endpoint", cfg.Endpoint,
		"broker_port", cfg.BrokerPort,
		"email", cfg.Email)

	select {
	case err := <-errCh:
		return fmt.Errorf("could not run server: %w", err)
	case <-ctx.Done():
		logger.Info("shutting down")
		return srv.Close()
	}
}
