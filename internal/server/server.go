// Package server initialises and runs the local mochi-mqtt broker used by
// connect-agent. It wires the hook layer, Unix socket listener, and inline client
// together so that callers only need a config.Config and a logger.
package server

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/canonical/connect-agent/internal/config"
	"github.com/canonical/connect-agent/internal/hooks"
)

// New creates a mochi-mqtt server, registers the provided connect-agent hook,
// and adds a Unix domain socket listener. The socket path is taken from
// cfg.SocketPath. The hook is constructed by the caller so it can be shared
// with the HTTP bridge.
func New(cfg config.Config, logger *slog.Logger, hook *hooks.Hook) (*mochi.Server, error) {
	srv := mochi.New(&mochi.Options{
		Logger:       logger,
		InlineClient: true,
	})

	opts := &hooks.HookOptions{
		Server: srv,
		Cfg:    cfg,
	}

	if err := srv.AddHook(hook, opts); err != nil {
		return nil, fmt.Errorf("could not add hook: %w", err)
	}

	// Ensure the socket directory exists before the listener tries to bind.
	if err := os.MkdirAll(filepath.Dir(cfg.SocketPath), 0755); err != nil { // #nosec G301
		return nil, fmt.Errorf("could not create socket directory: %w", err)
	}

	unix := listeners.NewUnixSock(listeners.Config{
		ID:      "u1",
		Address: cfg.SocketPath,
	})

	if err := srv.AddListener(unix); err != nil {
		return nil, fmt.Errorf("could not add Unix socket listener: %w", err)
	}

	// Make the socket accessible to other snaps connected via the content
	// interface. The default 0755 prevents non-root processes from connecting.
	if err := os.Chmod(cfg.SocketPath, 0666); err != nil { // #nosec G302
		return nil, fmt.Errorf("could not set socket permissions: %w", err)
	}

	return srv, nil
}
