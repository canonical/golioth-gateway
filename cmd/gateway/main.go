// Package main is the entry point for the Pouch BLE gateway daemon.
//
// The gateway acts as a BLE central: it scans for Zephyr MCUs advertising the
// Pouch GATT service, performs Pouch pairing and certificate exchange, and
// forwards device payloads upstream to a Pouch-compatible HTTP server.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/canonical/golioth-gateway/internal/bluez"
	"github.com/canonical/golioth-gateway/internal/config"
	"github.com/canonical/golioth-gateway/internal/logging"
	"github.com/canonical/golioth-gateway/internal/pouch"
	pouchble "github.com/canonical/golioth-gateway/internal/pouch/ble"
	pouchhttp "github.com/canonical/golioth-gateway/internal/pouch/http"
)

func main() {
	ctx := context.Background()
	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, w io.Writer) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	logger := logging.New(w)

	cfg, err := config.LoadGateway()
	if err != nil {
		return fmt.Errorf("cannot load configuration: %w", err)
	}

	mTLS, err := cfg.MTLSCert()
	if err != nil {
		return fmt.Errorf("cannot configure mTLS: %w", err)
	}
	var certs []tls.Certificate
	if mTLS != nil {
		certs = append(certs, *mTLS)
		logger.Info("configuring gateway with mTLS")
	}

	httpClient := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: cfg.InsecureTLS,
				Certificates:       certs,
			},
		},
	}
	if cfg.InsecureTLS {
		logger.Warn("TLS verification disabled — do not use in production")
	}

	certSrc := pouchhttp.NewCertSource(
		cfg.ServerAddress,
		cfg.ServerCertPath,
		pouchhttp.WithHTTPClient(httpClient),
		pouchhttp.WithLogger(logger),
		pouchhttp.WithCacheTTL(time.Duration(cfg.CertCacheTTLSeconds)*time.Second),
	)
	if err := certSrc.Init(ctx); err != nil {
		return fmt.Errorf("initial cert fetch: %w", err)
	}

	upstream := &pouchhttp.DeviceTransport{
		Client:         httpClient,
		Address:        cfg.ServerAddress,
		BrokerCertPath: cfg.ServerCertPath,
		DeviceCertPath: cfg.ServerDeviceCertPath,
		UplinkPath:     cfg.ServerUplinkPath,
	}
	client := pouch.NewClient(upstream, func() pouch.Info {
		return pouch.Info{}
	})

	passkey := passkeyHandlerFromMode(cfg.BLE.PasskeyMode, logger)
	if passkey == nil {
		return fmt.Errorf("GATEWAY_BLE_PASSKEY_MODE must be %q or %q", "auto", "manual")
	}
	adapter, err := bluez.NewAdapter(
		ctx,
		bluez.WithSecurityLevel(bluez.SecurityLevel4),
		bluez.WithPasskeyHandler(passkey),
		bluez.WithLogger(logger),
	)
	if err != nil {
		return fmt.Errorf("bluetooth adapter: %w", err)
	}
	defer func() {
		if cerr := adapter.Close(); cerr != nil {
			logger.Warn("closing BLE adapter", "error", cerr)
		}
	}()
	logger.Info("BLE transport selected",
		"target_macs", cfg.BLE.TargetMACs,
		"passkey_mode", cfg.BLE.PasskeyMode)
	downstream := pouchble.NewBrokerTransport(
		adapter,
		pouchble.WithPeripheralMACs(cfg.BLE.TargetMACs),
		pouchble.WithLogger(logger),
	)

	broker := pouch.NewBroker(downstream, certSrc, client, pouch.WithBrokerLogger(logger))

	logger.Info("pouch-gateway started", "server", cfg.ServerAddress)

	if err := broker.Serve(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("broker stopped: %w", err)
	}
	return nil
}

func passkeyHandlerFromMode(mode string, logger *slog.Logger) func(*bluez.Device, uint32) bool {
	switch mode {
	case "auto":
		return bluez.AutoConfirmPasskey(logger)
	case "manual":
		return bluez.ManualConfirmPasskey(logger)
	default:
		return nil
	}
}
