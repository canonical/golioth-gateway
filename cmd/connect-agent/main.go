// Package main is the entry point for the connect-agent snap daemon.
//
// connect-agent is a telemetry agent that runs as an MQTT bridge between local
// snaps and a remote MQTT broker. It authenticates to the remote broker using
// the device session macaroon read from snapd's state.json file.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/canonical/connect-agent/internal/config"
	"github.com/canonical/connect-agent/internal/hooks"
	"github.com/canonical/connect-agent/internal/httpserver"
	"github.com/canonical/connect-agent/internal/logging"
	"github.com/canonical/connect-agent/internal/server"
	"github.com/canonical/connect-agent/internal/tmsclient"
)

// shutdownSignals are the signals that trigger a graceful shutdown. snapd
// stops daemons with SIGTERM, so it must be trapped alongside SIGINT.
var shutdownSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM}

func main() {
	ctx := context.Background()
	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, w io.Writer) error {
	ctx, cancel := signal.NotifyContext(ctx, shutdownSignals...)
	defer cancel()

	logger := logging.New(w)

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("could not load configuration: %w", err)
	}

	accountID, err := tmsclient.EnsureRegistered(ctx, logger, cfg)
	if err != nil {
		return err
	}
	cfg.AccountID = accountID

	// Construct the hook in run() so it can be shared between the MQTT
	// server and the HTTP bridge.
	hook := hooks.New()

	srv, err := server.New(cfg, logger, hook)
	if err != nil {
		return fmt.Errorf("could not initialize server: %w", err)
	}

	if err := srv.Serve(); err != nil {
		return fmt.Errorf("could not start server: %w", err)
	}
	defer srv.Close() //nolint:errcheck

	// The remote broker connection is established by the time Serve returns,
	// so the HTTP bridge can be started safely.
	if cfg.HTTPEnabled {
		httpSrv := httpserver.New(cfg, logger, hook)
		go func() {
			if err := httpSrv.Serve(); err != nil {
				logger.Error("HTTP endpoint stopped", "error", err)
			}
		}()
		defer httpSrv.Close() //nolint:errcheck
	}

	logger.Info("connect-agent started",
		"endpoint", cfg.Endpoint,
		"socket", cfg.SocketPath,
		"http_enabled", cfg.HTTPEnabled,
		"http_port", cfg.HTTPPort,
		"email", cfg.Email)

	<-ctx.Done()
	logger.Info("shutting down")
	return nil
}
