// Package ble implements the Pouch broker transport over BLE/GATT.
package ble

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/canonical/golioth-gateway/internal/bluez"
	"github.com/canonical/golioth-gateway/internal/pouch"
)

// BrokerTransport is a pouch.BrokerTransport over BLE/BlueZ. It scans for
// peripherals matching the configured filter, performs Pouch-service
// discovery on each new connection, and emits a ready-to-use
// IncomingSession on the channel.
type BrokerTransport struct {
	adapter        scanner
	peripheralMACs []string
	logger         *slog.Logger
}

// BrokerTransportOption configures a BrokerTransport.
type BrokerTransportOption func(*BrokerTransport)

// WithLogger sets the transport's logger.
func WithLogger(l *slog.Logger) BrokerTransportOption {
	return func(t *BrokerTransport) { t.logger = l }
}

// WithPeripheralMACs restricts scanning to the given peripheral addresses.
func WithPeripheralMACs(macs []string) BrokerTransportOption {
	return func(t *BrokerTransport) { t.peripheralMACs = macs }
}

// NewBrokerTransport creates a BrokerTransport that scans using adapter.
func NewBrokerTransport(adapter *bluez.Adapter, opts ...BrokerTransportOption) *BrokerTransport {
	t := &BrokerTransport{
		adapter: bluezAdapter{Adapter: adapter},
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

	// draining guards ch's lifecycle: a sender registers with wg only while
	// !draining, and the watcher sets draining (under mu) before wg.Wait, so
	// no Add can race the Wait and every send completes before close(ch).
	var (
		mu       sync.Mutex
		draining bool
		wg       sync.WaitGroup
	)

	t.adapter.OnConnect(func(conn connection) {
		mu.Lock()
		if draining {
			// Shutdown has begun; don't start a session that could race the
			// close of ch. Disconnect the peer so it isn't left dangling.
			mu.Unlock()
			go t.disconnect(ctx, conn)
			return
		}
		wg.Add(1)
		mu.Unlock()
		go func() {
			defer wg.Done()
			if err := t.handleConnection(ctx, conn, ch); err != nil {
				t.logger.Error("handle peer connection", "address", conn.Address(), "error", err)
			}
		}()
	})

	t.adapter.OnDisconnect(func(conn connection, reason error) {
		t.logger.Info("peer disconnected", "address", conn.Address(), "reason", reason)
	})

	go func() {
		<-ctx.Done()
		// Stop admitting new senders before draining the in-flight ones.
		mu.Lock()
		draining = true
		mu.Unlock()

		// ctx is done, so StopScan must run on a fresh bounded context or the
		// StopDiscovery call would no-op against the cancelled ctx.
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := t.adapter.StopScan(stopCtx); err != nil {
			t.logger.Warn("stop scan", "error", err)
		}

		// All admitted senders have finished their select (sent or bailed on
		// ctx), so closing ch now cannot race a send.
		wg.Wait()
		close(ch)
	}()

	if err := t.adapter.StartScan(ctx, bluez.ScanFilter{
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

func (t *BrokerTransport) handleConnection(ctx context.Context, conn connection, ch chan<- pouch.IncomingSession) error {
	t.logger.Info("peer connected", "address", conn.Address())
	sess, err := newIncomingSession(ctx, conn, t.logger)
	if err != nil {
		t.disconnect(ctx, conn)
		return fmt.Errorf("create session: %w", err)
	}
	select {
	case <-ctx.Done():
		t.disconnect(ctx, conn)
		return nil
	case ch <- sess:
		return nil
	}
}

// disconnect tears down a peer connection on a fresh bounded context, since the
// caller's ctx may already be cancelled (during shutdown or after a ctx-bail).
func (t *BrokerTransport) disconnect(ctx context.Context, conn connection) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = conn.Disconnect(cleanupCtx)
}
