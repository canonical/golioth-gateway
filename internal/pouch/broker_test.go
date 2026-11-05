package pouch_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/canonical/golioth-gateway/internal/pouch"
	"github.com/canonical/golioth-gateway/internal/pouch/mock"
	tmock "github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// Generated mocks live in ./mock; NewMock*(t) auto-asserts .On expectations
// via t.Cleanup.

// Happy path: every verb runs and values thread between sessions (checked by
// argument matching). Call order is deliberately not asserted.
func TestBrokerHandleSuccess(t *testing.T) {
	ctx := context.Background()
	in := mock.NewMockIncomingSession(t)
	out := mock.NewMockOutgoingSession(t)
	certSrc := mock.NewMockBrokerCertificateSource(t)
	handler := mock.NewMockUplinkHandler(t)

	in.On("ReadPeerInfo", ctx).Return(pouch.Info{Flags: 1}, nil)
	certSrc.On("Certificate", ctx).Return([]byte("cert"), nil)
	in.On("WriteBrokerCertificate", ctx, []byte("cert")).Return(nil)
	handler.On("Begin", ctx).Return(out, nil)
	in.On("ReadDeviceCertificate", ctx).Return([]byte("devcert"), nil)
	out.On("WriteDeviceCertificate", ctx, []byte("devcert")).Return(nil)
	in.On("ReadUplink", ctx).Return([]byte("up"), nil)
	out.On("WriteUplink", ctx, []byte("up")).Return(nil)
	out.On("ReadDownlink", ctx).Return([]byte("down"), nil)
	in.On("WriteDownlink", ctx, []byte("down")).Return(nil)
	in.On("Close").Return(nil)
	out.On("Close").Return(nil)

	b := pouch.NewBroker(nil, certSrc, handler)
	require.NoError(t, b.Handle(ctx, in))
}

// Each step fails in turn: Handle returns the wrapped error and closes both
// sessions (once opened). Steps after the failure are left unstubbed, so a
// stray call fails the test.
func TestBrokerHandleClosesSessionsOnError(t *testing.T) {
	cases := []struct {
		failAt   string
		wrap     string // the context handle wraps the failing step's error with
		outBegun bool   // outgoing session created before the failure
	}{
		{"ReadPeerInfo", "read peer info", false},
		{"Certificate", "fetch broker certificate", false},
		{"WriteBrokerCertificate", "write broker certificate", false},
		{"Begin", "begin uplink session", false},
		{"ReadDeviceCertificate", "read device certificate", true},
		{"WriteDeviceCertificate", "forward device certificate", true},
		{"ReadUplink", "read uplink", true},
		{"WriteUplink", "forward uplink", true},
		{"ReadDownlink", "read downlink", true},
		{"WriteDownlink", "write downlink", true},
	}
	for _, tc := range cases {
		t.Run(tc.failAt, func(t *testing.T) {
			ctx := context.Background()
			in := mock.NewMockIncomingSession(t)
			out := mock.NewMockOutgoingSession(t)
			certSrc := mock.NewMockBrokerCertificateSource(t)
			handler := mock.NewMockUplinkHandler(t)
			boom := errors.New("boom")

			// Succeed up to failAt (which returns boom); leave later steps unstubbed.
			done := false
			step := func(name string, success, failure func()) {
				switch {
				case done:
				case name == tc.failAt:
					failure()
					done = true
				default:
					success()
				}
			}

			step("ReadPeerInfo",
				func() { in.On("ReadPeerInfo", ctx).Return(pouch.Info{}, nil) },
				func() { in.On("ReadPeerInfo", ctx).Return(pouch.Info{}, boom) })
			step("Certificate",
				func() { certSrc.On("Certificate", ctx).Return([]byte("cert"), nil) },
				func() { certSrc.On("Certificate", ctx).Return(nil, boom) })
			step("WriteBrokerCertificate",
				func() { in.On("WriteBrokerCertificate", ctx, []byte("cert")).Return(nil) },
				func() { in.On("WriteBrokerCertificate", ctx, []byte("cert")).Return(boom) })
			step("Begin",
				func() { handler.On("Begin", ctx).Return(out, nil) },
				func() { handler.On("Begin", ctx).Return(nil, boom) })
			step("ReadDeviceCertificate",
				func() { in.On("ReadDeviceCertificate", ctx).Return([]byte("dc"), nil) },
				func() { in.On("ReadDeviceCertificate", ctx).Return(nil, boom) })
			step("WriteDeviceCertificate",
				func() { out.On("WriteDeviceCertificate", ctx, []byte("dc")).Return(nil) },
				func() { out.On("WriteDeviceCertificate", ctx, []byte("dc")).Return(boom) })
			step("ReadUplink",
				func() { in.On("ReadUplink", ctx).Return([]byte("up"), nil) },
				func() { in.On("ReadUplink", ctx).Return(nil, boom) })
			step("WriteUplink",
				func() { out.On("WriteUplink", ctx, []byte("up")).Return(nil) },
				func() { out.On("WriteUplink", ctx, []byte("up")).Return(boom) })
			step("ReadDownlink",
				func() { out.On("ReadDownlink", ctx).Return([]byte("dn"), nil) },
				func() { out.On("ReadDownlink", ctx).Return(nil, boom) })
			step("WriteDownlink",
				func() { in.On("WriteDownlink", ctx, []byte("dn")).Return(nil) },
				func() { in.On("WriteDownlink", ctx, []byte("dn")).Return(boom) })

			in.On("Close").Return(nil)
			if tc.outBegun {
				out.On("Close").Return(nil)
			}

			b := pouch.NewBroker(nil, certSrc, handler)
			err := b.Handle(ctx, in)
			require.ErrorIs(t, err, boom)
			require.ErrorContains(t, err, tc.wrap)
		})
	}
}

func TestBrokerServeListenError(t *testing.T) {
	tr := mock.NewMockBrokerTransport(t)
	tr.On("Listen", tmock.Anything).Return(nil, errors.New("listen failed"))
	b := pouch.NewBroker(tr, mock.NewMockBrokerCertificateSource(t), mock.NewMockUplinkHandler(t))
	require.Error(t, b.Serve(context.Background()))
}

func TestBrokerServeContextCancel(t *testing.T) {
	var ch <-chan pouch.IncomingSession = make(chan pouch.IncomingSession)
	tr := mock.NewMockBrokerTransport(t)
	tr.On("Listen", tmock.Anything).Return(ch, nil)
	b := pouch.NewBroker(tr, mock.NewMockBrokerCertificateSource(t), mock.NewMockUplinkHandler(t))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, b.Serve(ctx), context.Canceled)
}

// Serve dispatches each received session to handle in a goroutine. handle's
// deferred Close signals done, so we join the goroutine without polling.
func TestBrokerServeDispatchesSession(t *testing.T) {
	in := mock.NewMockIncomingSession(t)
	done := make(chan struct{})
	in.On("ReadPeerInfo", tmock.Anything).Return(pouch.Info{}, errors.New("boom"))
	in.On("Close").Return(nil).Run(func(tmock.Arguments) { close(done) })

	ch := make(chan pouch.IncomingSession, 1)
	ch <- in
	close(ch)
	var recv <-chan pouch.IncomingSession = ch
	tr := mock.NewMockBrokerTransport(t)
	tr.On("Listen", tmock.Anything).Return(recv, nil)

	b := pouch.NewBroker(tr, mock.NewMockBrokerCertificateSource(t), mock.NewMockUplinkHandler(t),
		pouch.WithBrokerLogger(slog.New(slog.DiscardHandler)))
	require.NoError(t, b.Serve(context.Background()))

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("session was not dispatched to handle")
	}
}

func TestBrokerServeChannelClose(t *testing.T) {
	ch := make(chan pouch.IncomingSession)
	close(ch)
	var recv <-chan pouch.IncomingSession = ch
	tr := mock.NewMockBrokerTransport(t)
	tr.On("Listen", tmock.Anything).Return(recv, nil)
	b := pouch.NewBroker(tr, mock.NewMockBrokerCertificateSource(t), mock.NewMockUplinkHandler(t))
	require.NoError(t, b.Serve(context.Background()))
}
