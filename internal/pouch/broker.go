// Package pouch implements the transport-agnostic Pouch sync protocol.
package pouch

import (
	"context"
	"fmt"
	"log/slog"
)

// Broker accepts Pouch sessions from a BrokerTransport and runs the
// per-session protocol against an UplinkHandler. The Broker is
// transport-agnostic; all transport-specific behavior lives behind the
// IncomingSession interface.
type Broker struct {
	transport BrokerTransport
	certSrc   BrokerCertificateSource
	handler   UplinkHandler
	logger    *slog.Logger
}

// BrokerOption configures a Broker.
type BrokerOption func(*Broker)

// WithBrokerLogger sets the Broker's logger.
func WithBrokerLogger(l *slog.Logger) BrokerOption {
	return func(b *Broker) { b.logger = l }
}

// NewBroker creates a Broker that serves sessions from t, sourcing broker
// certificates from certSrc and dispatching uplinks to h.
func NewBroker(t BrokerTransport, certSrc BrokerCertificateSource, h UplinkHandler, opts ...BrokerOption) *Broker {
	b := &Broker{
		transport: t,
		certSrc:   certSrc,
		handler:   h,
		logger:    slog.Default(),
	}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

// Serve begins accepting sessions and dispatches each one in its own
// goroutine. Returns when ctx is cancelled or the transport's session
// channel closes.
func (b *Broker) Serve(ctx context.Context) error {
	sessions, err := b.transport.Listen(ctx)
	if err != nil {
		return err
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case sess, ok := <-sessions:
			if !ok {
				return nil
			}
			go func() {
				if err := b.handle(ctx, sess); err != nil {
					b.logger.Error("session handler failed", "error", err)
				}
			}()
		}
	}
}

func (b *Broker) handle(ctx context.Context, sess IncomingSession) error {
	defer func() {
		if err := sess.Close(); err != nil {
			b.logger.Warn("closing incoming session", "error", err)
		}
	}()

	info, err := sess.ReadPeerInfo(ctx)
	if err != nil {
		return fmt.Errorf("read peer info: %w", err)
	}
	b.logger.Debug("session opened", "info", info)

	cert, err := b.certSrc.Certificate(ctx)
	if err != nil {
		return fmt.Errorf("fetch broker certificate: %w", err)
	}
	if err := sess.WriteBrokerCertificate(ctx, cert); err != nil {
		return fmt.Errorf("write broker certificate: %w", err)
	}

	out, err := b.handler.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin uplink session: %w", err)
	}
	defer func() {
		if err := out.Close(); err != nil {
			b.logger.Warn("closing uplink session", "error", err)
		}
	}()

	deviceCert, err := sess.ReadDeviceCertificate(ctx)
	if err != nil {
		return fmt.Errorf("read device certificate: %w", err)
	}
	if err := out.WriteDeviceCertificate(ctx, deviceCert); err != nil {
		return fmt.Errorf("forward device certificate: %w", err)
	}

	uplink, err := sess.ReadUplink(ctx)
	if err != nil {
		return fmt.Errorf("read uplink: %w", err)
	}
	if err := out.WriteUplink(ctx, uplink); err != nil {
		return fmt.Errorf("forward uplink: %w", err)
	}

	downlink, err := out.ReadDownlink(ctx)
	if err != nil {
		return fmt.Errorf("read downlink: %w", err)
	}

	if err := sess.WriteDownlink(ctx, downlink); err != nil {
		return fmt.Errorf("write downlink: %w", err)
	}
	return nil
}
