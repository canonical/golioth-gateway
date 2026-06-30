package ble

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/canonical/connect-agent/internal/pouch"
)

const (
	// gatewayWindowSize is the number of packets that can be in-flight
	// from the gateway to the peripheral at once.
	gatewayWindowSize byte = 4

	// minimumATTMTU is the BLE spec floor for ATT_MTU
	minimumATTMTU = 23

	// ackRetransmitInterval is how often the receiver re-sends its ACK while
	// waiting for the FIN (see recvFromChar for why retransmission is needed).
	ackRetransmitInterval = 300 * time.Millisecond

	// receiveTimeout bounds a single recvFromChar so a wedged transfer fails
	// instead of retransmitting ACKs forever.
	receiveTimeout = 20 * time.Second
)

// IncomingSession is a pouch.IncomingSession backed by a single BLE
// connection. The five protocol verbs map onto five GATT characteristics.
//
// WriteBrokerCertificate uses the Info cached during ReadPeerInfo to skip
// pushing the cert when the peer's SNR matches — this is the wire-level
// optimization that lives inside the transport, not the broker.
type IncomingSession struct {
	conn   connection
	logger *slog.Logger

	infoChar       characteristic
	serverCertChar characteristic
	uplinkChar     characteristic
	downlinkChar   characteristic
	deviceCertChar characteristic

	receiveTimeout        time.Duration
	ackRetransmitInterval time.Duration

	peerInfoMu  sync.Mutex
	peerInfo    pouch.Info
	peerInfoSet bool

	closeOnce sync.Once
	closed    chan struct{}
}

// newIncomingSession discovers the Pouch GATT service and characteristics
// on conn and returns a session wired to them.
func newIncomingSession(ctx context.Context, conn connection, logger *slog.Logger) (*IncomingSession, error) {
	services, err := conn.DiscoverServices(ctx)
	if err != nil {
		return nil, fmt.Errorf("discover services: %w", err)
	}
	var pouchService gattService
	for _, svc := range services {
		if svc.UUID() == serviceUUID {
			pouchService = svc
			break
		}
	}
	if pouchService == nil {
		return nil, fmt.Errorf("pouch service not found on %s", conn.Address())
	}

	chars, err := pouchService.DiscoverCharacteristics(ctx)
	if err != nil {
		return nil, fmt.Errorf("discover characteristics: %w", err)
	}

	s := &IncomingSession{
		conn:                  conn,
		logger:                logger,
		receiveTimeout:        receiveTimeout,
		ackRetransmitInterval: ackRetransmitInterval,
		closed:                make(chan struct{}),
	}
	for _, ch := range chars {
		switch ch.UUID() {
		case infoUUID:
			s.infoChar = ch
		case serverCertUUID:
			s.serverCertChar = ch
		case uplinkUUID:
			s.uplinkChar = ch
		case downlinkUUID:
			s.downlinkChar = ch
		case deviceCertUUID:
			s.deviceCertChar = ch
		}
	}
	if s.infoChar == nil || s.serverCertChar == nil || s.uplinkChar == nil ||
		s.downlinkChar == nil || s.deviceCertChar == nil {
		return nil, errors.New("required Pouch characteristics not found")
	}
	return s, nil
}

// ReadPeerInfo reads and decodes the peer's Info, caching it for later
// certificate-skip decisions.
func (s *IncomingSession) ReadPeerInfo(ctx context.Context) (pouch.Info, error) {
	raw, err := s.recvFromChar(ctx, s.infoChar)
	if err != nil {
		return pouch.Info{}, fmt.Errorf("read peer info: %w", err)
	}
	info, err := pouch.DecodeInfo(raw)
	if err != nil {
		return pouch.Info{}, fmt.Errorf("decode peer info: %w", err)
	}
	s.peerInfoMu.Lock()
	s.peerInfo = info
	s.peerInfoSet = true
	s.peerInfoMu.Unlock()
	return info, nil
}

// WriteBrokerCertificate sends the broker's certificate to the peer, skipping
// the push when the peer already reported a matching cert serial number.
func (s *IncomingSession) WriteBrokerCertificate(ctx context.Context, cert []byte) error {
	if len(cert) == 0 {
		return errors.New("empty broker cert")
	}

	s.peerInfoMu.Lock()
	info := s.peerInfo
	have := s.peerInfoSet
	s.peerInfoMu.Unlock()

	if have && len(info.ServerCertSNR) > 0 {
		local, err := certSNR(cert)
		if err != nil {
			return fmt.Errorf("parse local cert SNR: %w", err)
		}
		if bytes.Equal(local, info.ServerCertSNR) {
			s.logger.Debug("peer has current broker cert; skipping push")
			return nil
		}
	}

	der, err := certDER(cert)
	if err != nil {
		return fmt.Errorf("get cert DER: %w", err)
	}
	return s.sendOnChar(ctx, s.serverCertChar, der)
}

// ReadDeviceCertificate reads the peer's device certificate.
func (s *IncomingSession) ReadDeviceCertificate(ctx context.Context) ([]byte, error) {
	return s.recvFromChar(ctx, s.deviceCertChar)
}

// ReadUplink reads the peer's uplink payload.
func (s *IncomingSession) ReadUplink(ctx context.Context) ([]byte, error) {
	return s.recvFromChar(ctx, s.uplinkChar)
}

// WriteDownlink sends a downlink payload to the peer. An empty payload is a no-op.
func (s *IncomingSession) WriteDownlink(ctx context.Context, payload []byte) error {
	if len(payload) == 0 {
		// Nothing to send; the protocol allows an empty downlink and we
		// elide the wire write.
		return nil
	}
	return s.sendOnChar(ctx, s.downlinkChar, payload)
}

// Close ends the session and disconnects the peer. It is safe to call more than once.
func (s *IncomingSession) Close() error {
	s.closeOnce.Do(func() {
		close(s.closed)
	})
	// Close has no caller ctx, and teardown must reach BlueZ even when the
	// session ended via cancellation. Use a fresh, bounded context.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.conn.Disconnect(ctx); err != nil {
		s.logger.Warn("disconnect", "address", s.conn.Address(), "error", err)
	}
	return nil
}

// recvFromChar runs the receive side of a transfer on ch until it completes
// with a FIN (or ctx/session/connection ends, or it times out).
//
// The peripheral's sender opens on subscribe, waits for an ACK before sending,
// and only FINs after the ACK of its last packet — and it silently drops ACKs
// that arrive before it is ready. So we retransmit the ACK until the FIN and
// hold the subscription open throughout.
func (s *IncomingSession) recvFromChar(ctx context.Context, ch characteristic) ([]byte, error) {
	type result struct {
		payload []byte
		err     error
	}
	done := make(chan result, 1)

	rcv := newReceiver(gatewayWindowSize,
		func(a []byte) error { return ch.Write(ctx, a) },
		func(payload []byte) {
			select {
			case done <- result{payload: payload}:
			default:
			}
		},
	)

	ch.OnNotify(func(data []byte) {
		if err := rcv.receive(data); err != nil {
			select {
			case done <- result{err: err}:
			default:
			}
		}
	})

	if err := ch.Subscribe(ctx); err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	defer func() {
		// Detach from ctx: on cancellation we still need StopNotify to reach
		// BlueZ, or the notification session leaks while the daemon runs on.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := ch.Unsubscribe(cleanupCtx); err != nil {
			s.logger.Warn("unsubscribe failed", "error", err)
		}
	}()

	// Opening ACK; retransmitted by the ticker below. Write failures are
	// expected and transient (sender may not be open yet) — log and retry.
	sendACK := func() {
		if err := ch.Write(ctx, rcv.currentACK()); err != nil {
			s.logger.Debug("ack write failed; will retransmit", "error", err)
		}
	}
	sendACK()

	ticker := time.NewTicker(s.ackRetransmitInterval)
	defer ticker.Stop()

	timeout := time.NewTimer(s.receiveTimeout)
	defer timeout.Stop()

	for {
		select {
		case r := <-done:
			return r.payload, r.err
		case <-ticker.C:
			sendACK()
		case <-timeout.C:
			return nil, errors.New("timed out waiting for transfer to complete")
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.conn.Done():
			return nil, errors.New("peer disconnected")
		case <-s.closed:
			return nil, errors.New("session closed")
		}
	}
}

// sendOnChar packetizes data and pushes it through ch using a sender.
func (s *IncomingSession) sendOnChar(ctx context.Context, ch characteristic, data []byte) error {
	done := make(chan error, 1)

	snd := newSender(s.logger,
		func(p []byte) error { return ch.Write(ctx, p) },
		func() {
			select {
			case done <- nil:
			default:
			}
		},
		func(err error) {
			select {
			case done <- err:
			default:
			}
		},
	)

	ch.OnNotify(func(data []byte) {
		snd.handleACK(data)
	})

	if err := ch.Subscribe(ctx); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := ch.Unsubscribe(cleanupCtx); err != nil {
			s.logger.Warn("unsubscribe failed", "error", err)
		}
	}()

	mtu := minimumATTMTU
	if negotiated, err := ch.MTU(ctx); err != nil {
		s.logger.Warn("ATT MTU unavailable; using minimum", "minimum", minimumATTMTU, "error", err)
	} else if negotiated >= minimumATTMTU {
		mtu = negotiated
	} else {
		s.logger.Warn("negotiated ATT MTU below minimum; using minimum",
			"negotiated", negotiated, "minimum", minimumATTMTU)
	}
	s.logger.Debug("sending with ATT MTU", "mtu", mtu, "char", ch.UUID())

	pktz := newPacketizer(mtu)
	pkts, err := pktz.packets(data)
	if err != nil {
		return fmt.Errorf("packetize: %w", err)
	}

	snd.start(pkts)

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-s.closed:
		return errors.New("session closed")
	}
}
