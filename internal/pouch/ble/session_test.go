package ble

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/canonical/golioth-gateway/internal/bluez"
	"github.com/canonical/golioth-gateway/internal/pouch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestSession builds an IncomingSession wired to the given chars with fast timing.
func newTestSession(chars map[bluez.UUID]*fakeChar, conn connection) *IncomingSession {
	return &IncomingSession{
		conn:                  conn,
		logger:                slogDiscard(),
		infoChar:              chars[infoUUID],
		serverCertChar:        chars[serverCertUUID],
		uplinkChar:            chars[uplinkUUID],
		downlinkChar:          chars[downlinkUUID],
		deviceCertChar:        chars[deviceCertUUID],
		receiveTimeout:        100 * time.Millisecond,
		ackRetransmitInterval: 10 * time.Millisecond,
		closed:                make(chan struct{}),
	}
}

func TestNewIncomingSession(t *testing.T) {
	const wrongUUID bluez.UUID = "0000beef-0000-1000-8000-00805f9b34fb"

	tests := []struct {
		name        string
		serviceUUID bluez.UUID
		omit        bluez.UUID // characteristic to drop ("" = none)
		wantErr     error
	}{
		{
			name:        "service not found",
			serviceUUID: wrongUUID,
			wantErr:     errors.New("pouch service not found on AA:BB:CC:DD:EE:FF"),
		},
		{
			name:        "missing characteristic",
			serviceUUID: serviceUUID,
			omit:        uplinkUUID,
			wantErr:     errors.New("required Pouch characteristics not found"),
		},
		{
			name:        "all present",
			serviceUUID: serviceUUID,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			chars := allChars()
			if tc.omit != "" {
				delete(chars, tc.omit)
			}
			var list []characteristic
			for _, c := range chars {
				list = append(list, c)
			}
			conn := newFakeConn()
			conn.services = []gattService{&fakeService{uuid: tc.serviceUUID, chars: list}}

			s, err := newIncomingSession(context.Background(), conn, slogDiscard())
			if tc.wantErr != nil {
				require.EqualError(t, err, tc.wantErr.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, infoUUID, s.infoChar.UUID())
			assert.Equal(t, uplinkUUID, s.uplinkChar.UUID())
		})
	}
}

func TestWriteBrokerCertificateEmpty(t *testing.T) {
	s := newTestSession(allChars(), newFakeConn())
	err := s.WriteBrokerCertificate(context.Background(), nil)
	require.Error(t, err)
}

func TestWriteBrokerCertificateSNRMatchSkips(t *testing.T) {
	c := makeTestCert(t, 7)
	chars := allChars()
	s := newTestSession(chars, newFakeConn())
	// Cache peer info with matching SNR.
	s.peerInfo = pouch.Info{ServerCertSNR: c.SNR}
	s.peerInfoSet = true
	require.NoError(t, s.WriteBrokerCertificate(context.Background(), c.PEM))
	assert.Equal(t, 0, chars[serverCertUUID].writeCount(), "matching SNR must skip the push")
}

func TestWriteBrokerCertificateSNRMismatchWrites(t *testing.T) {
	have := makeTestCert(t, 7)
	push := makeTestCert(t, 8)
	chars := allChars()
	// The server cert char must complete a send: ACK each data packet, drop FIN.
	driveSendOnChar(chars[serverCertUUID])
	s := newTestSession(chars, newFakeConn())
	s.peerInfo = pouch.Info{ServerCertSNR: have.SNR}
	s.peerInfoSet = true
	require.NoError(t, s.WriteBrokerCertificate(context.Background(), push.PEM))
	assert.Greater(t, chars[serverCertUUID].writeCount(), 0)
	assert.True(t, bytes.HasPrefix(push.PEM, chars[serverCertUUID].writes[0][headerSize:]))
}

func TestWriteDownlinkEmptyIsNoOp(t *testing.T) {
	chars := allChars()
	s := newTestSession(chars, newFakeConn())
	require.NoError(t, s.WriteDownlink(context.Background(), nil))
	assert.Equal(t, 0, chars[downlinkUUID].writeCount())
}

func TestSendUsesNegotiatedMTU(t *testing.T) {
	errNoMTU := errors.New("mtu unavailable")
	tests := []struct {
		name      string
		mtu       int
		mtuErr    error
		wantChunk int // payload bytes per data packet
	}{
		{name: "negotiated MTU sizes the chunk", mtu: 100, wantChunk: 100 - 3 - headerSize},
		{name: "spec-minimum MTU is used", mtu: 23, wantChunk: 23 - 3 - headerSize},
		{name: "below-minimum MTU falls back to spec minimum", mtu: 5, wantChunk: 23 - 3 - headerSize},
		{name: "unavailable MTU falls back to spec minimum", mtuErr: errNoMTU, wantChunk: 23 - 3 - headerSize},
		{name: "zero MTU falls back to spec minimum", mtu: 0, wantChunk: 23 - 3 - headerSize},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			chars := allChars()
			dl := chars[downlinkUUID]
			dl.mtu = tc.mtu
			dl.mtuErr = tc.mtuErr
			driveSendOnChar(dl)
			s := newTestSession(chars, newFakeConn())

			payload := bytes.Repeat([]byte{0xAB}, 300)
			require.NoError(t, s.WriteDownlink(context.Background(), payload))

			dl.mu.Lock()
			defer dl.mu.Unlock()
			require.NotEmpty(t, dl.writes)
			first := dl.writes[0]
			require.False(t, isDataFIN(first), "first write should be a data packet")
			assert.Equal(t, tc.wantChunk, len(first)-headerSize)
		})
	}
}

func TestRecvFromChar(t *testing.T) {
	tests := []struct {
		name        string
		setup       func(s *IncomingSession, chars map[bluez.UUID]*fakeChar, conn *fakeConn, cancel context.CancelFunc)
		wantPayload []byte
		wantErr     error
	}{
		{
			name: "completes on FIN",
			// On the gateway's opening ACK, reply with one data packet then FIN.
			setup: func(_ *IncomingSession, chars map[bluez.UUID]*fakeChar, _ *fakeConn, _ context.CancelFunc) {
				driveReceiveOnChar(chars[infoUUID], [][]byte{
					{flagFirst | flagLast, 0x00, 0xA1, 0xA1},
					{flagFin, codeACK},
				})
			},
			wantPayload: []byte{0xA1, 0xA1},
		},
		{
			name:    "times out",
			setup:   func(_ *IncomingSession, _ map[bluez.UUID]*fakeChar, _ *fakeConn, _ context.CancelFunc) {}, // never notifies
			wantErr: errors.New("timed out waiting for transfer to complete"),
		},
		{
			name: "context canceled",
			setup: func(_ *IncomingSession, _ map[bluez.UUID]*fakeChar, _ *fakeConn, cancel context.CancelFunc) {
				cancel()
			},
			wantErr: context.Canceled,
		},
		{
			name: "peer disconnected",
			setup: func(_ *IncomingSession, _ map[bluez.UUID]*fakeChar, conn *fakeConn, _ context.CancelFunc) {
				close(conn.done)
			},
			wantErr: errors.New("peer disconnected"),
		},
		{
			name: "session closed",
			setup: func(s *IncomingSession, _ map[bluez.UUID]*fakeChar, _ *fakeConn, _ context.CancelFunc) {
				close(s.closed)
			},
			wantErr: errors.New("session closed"),
		},
		{
			name: "subscribe error",
			setup: func(_ *IncomingSession, chars map[bluez.UUID]*fakeChar, _ *fakeConn, _ context.CancelFunc) {
				chars[infoUUID].subErr = errSubscribe
			},
			wantErr: errors.New("subscribe: subscribe failed"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			chars := allChars()
			conn := newFakeConn()
			s := newTestSession(chars, conn)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			tc.setup(s, chars, conn, cancel)

			got, err := s.recvFromChar(ctx, chars[infoUUID])
			if tc.wantErr != nil {
				require.EqualError(t, err, tc.wantErr.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantPayload, got)
		})
	}
}

func TestCloseIdempotent(t *testing.T) {
	conn := newFakeConn()
	s := newTestSession(allChars(), conn)
	require.NoError(t, s.Close())
	require.NoError(t, s.Close())
	assert.Equal(t, 2, conn.disconnectCount()) // Disconnect attempted each Close; closed chan guarded by Once
}

func TestRecvFromCharCleanupUsesLiveCtxAfterCancel(t *testing.T) {
	chars := allChars()
	conn := newFakeConn()
	s := newTestSession(chars, conn)
	ctx, cancel := context.WithCancel(context.Background())

	// Cancel before the receive starts so recvFromChar returns immediately on
	// ctx.Done() and runs its Unsubscribe defer.
	cancel()

	_, err := s.recvFromChar(ctx, chars[infoUUID])
	require.ErrorIs(t, err, context.Canceled)

	info := chars[infoUUID]
	info.mu.Lock()
	defer info.mu.Unlock()
	require.Equal(t, 1, info.unsubscribed, "Unsubscribe must run on cleanup")
	assert.NoError(t, info.unsubCtxErr,
		"Unsubscribe must receive a live ctx, not the cancelled parent")
}

func TestSendOnCharCleanupUsesLiveCtxAfterCancel(t *testing.T) {
	chars := allChars()
	conn := newFakeConn()
	s := newTestSession(chars, conn)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := s.sendOnChar(ctx, chars[downlinkUUID], []byte{0x01, 0x02})
	require.ErrorIs(t, err, context.Canceled)

	dc := chars[downlinkUUID]
	dc.mu.Lock()
	defer dc.mu.Unlock()
	require.Equal(t, 1, dc.unsubscribed, "Unsubscribe must run on cleanup")
	assert.NoError(t, dc.unsubCtxErr,
		"Unsubscribe must receive a live ctx, not the cancelled parent")
}

var errSubscribe = errors.New("subscribe failed")

// driveReceiveOnChar makes a fakeChar reply to the gateway's ACK writes by
// delivering the given scripted packets, one per write, on a goroutine.
func driveReceiveOnChar(c *fakeChar, packets [][]byte) {
	var idx int
	c.onWrite = func([]byte) error {
		if idx < len(packets) {
			pkt := packets[idx]
			idx++
			go c.notify(pkt)
		}
		return nil
	}
}

// driveSendOnChar makes a fakeChar ACK every data packet the gateway sends and
// stay silent on the FIN, so a sender-side transfer completes.
func driveSendOnChar(c *fakeChar) {
	var seq byte
	c.onWrite = func(pkt []byte) error {
		if isDataFIN(pkt) {
			return nil // sender completes on FIN write; no ACK expected
		}
		s := seq
		seq++
		go c.notify(makeACK(s, gatewayWindowSize))
		return nil
	}
}
