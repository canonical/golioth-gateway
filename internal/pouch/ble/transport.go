package ble

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/canonical/connect-agent/internal/bluez"
	"github.com/canonical/connect-agent/internal/pouch"
)

// BrokerTransport is a pouch.BrokerTransport over BLE/BlueZ. It scans for
// peripherals matching the configured filter, performs Pouch-service
// discovery on each new connection, and emits a ready-to-use
// IncomingSession on the channel.
type BrokerTransport struct {
	adapter        *bluez.Adapter
	peripheralMACs []string
	logger         *slog.Logger
}

type BrokerTransportOption func(*BrokerTransport)

func WithLogger(l *slog.Logger) BrokerTransportOption {
	return func(t *BrokerTransport) { t.logger = l }
}

func WithPeripheralMACs(macs []string) BrokerTransportOption {
	return func(t *BrokerTransport) { t.peripheralMACs = macs }
}

func NewBrokerTransport(adapter *bluez.Adapter, opts ...BrokerTransportOption) *BrokerTransport {
	t := &BrokerTransport{
		adapter: adapter,
		logger:  slog.Default(),
	}
	for _, opt := range opts {
		opt(t)
	}
	return t
}

// Listen begins scanning and returns a channel of IncomingSessions.
// Sessions are emitted as peers connect; the goroutine handling each
// connection bails out (and disconnects) if ctx is cancelled before the
// broker accepts the session.
func (t *BrokerTransport) Listen(ctx context.Context) (<-chan pouch.IncomingSession, error) {
	ch := make(chan pouch.IncomingSession)

	t.adapter.OnConnect(func(conn *bluez.Connection) {
		go func() {
			if err := t.handleConnection(ctx, conn, ch); err != nil {
				t.logger.Error("handle peer connection", "address", conn.Device().Address(), "error", err)
			}
		}()
	})

	t.adapter.OnDisconnect(func(conn *bluez.Connection, reason error) {
		t.logger.Info("peer disconnected", "address", conn.Device().Address(), "reason", reason)
	})

	go func() {
		<-ctx.Done()
		if err := t.adapter.StopScan(); err != nil {
			t.logger.Warn("stop scan", "error", err)
		}
	}()

	if err := t.adapter.StartScan(bluez.ScanFilter{
		ServiceUUID:       serviceUUID,
		ServiceDataAccept: pouchSyncRequested,
		PeripheralMACs:    t.peripheralMACs,
		// Pouch reconnects after every session — re-evaluate the
		// SYNC_REQUEST gate on every advert (RSSI) and on AD payload
		// changes (ServiceData) so we pick up flag transitions.
		ReconnectTriggers: []string{"RSSI", "ServiceData"},
	}); err != nil {
		return nil, err
	}

	return ch, nil
}

func (t *BrokerTransport) handleConnection(ctx context.Context, conn *bluez.Connection, ch chan<- pouch.IncomingSession) error {
	t.logger.Info("peer connected", "address", conn.Device().Address())
	sess, err := newIncomingSession(conn, t.logger)
	if err != nil {
		_ = conn.Disconnect()
		return fmt.Errorf("create session: %w", err)
	}
	select {
	case <-ctx.Done():
		_ = conn.Disconnect()
		return nil
	case ch <- sess:
		return nil
	}
}
