package pouch_test

import (
	"context"
	"errors"
	"testing"

	"github.com/canonical/golioth-gateway/internal/pouch"
	"github.com/canonical/golioth-gateway/internal/pouch/mock"
	"github.com/stretchr/testify/require"
)

func TestClientBeginSuccess(t *testing.T) {
	ctx := context.Background()
	out := mock.NewMockOutgoingSession(t)
	tr := mock.NewMockDeviceTransport(t)
	tr.On("Connect", ctx).Return(out, nil)
	// Arg match verifies the Info provider's output reaches WritePeerInfo.
	out.On("WritePeerInfo", ctx, pouch.Info{Flags: 1}).Return(nil)
	out.On("ReadBrokerCertificate", ctx).Return([]byte("cert"), nil)

	c := pouch.NewClient(tr, func() pouch.Info { return pouch.Info{Flags: 1} })
	sess, err := c.Begin(ctx)
	require.NoError(t, err)
	require.NotNil(t, sess)
	out.AssertNotCalled(t, "Close") // caller owns the session on success
}

// Each preamble step fails in turn: Begin returns the wrapped error and closes
// the session once Connect has opened it. Later steps are left unstubbed.
func TestClientBeginClosesSessionOnError(t *testing.T) {
	cases := []struct {
		failAt     string
		wrap       string // the context Begin wraps the failing step's error with
		sessOpened bool   // Connect succeeded, so the session must be closed
	}{
		{"Connect", "connect", false},
		{"WritePeerInfo", "write peer info", true},
		{"ReadBrokerCertificate", "read broker certificate", true},
	}
	for _, tc := range cases {
		t.Run(tc.failAt, func(t *testing.T) {
			ctx := context.Background()
			out := mock.NewMockOutgoingSession(t)
			tr := mock.NewMockDeviceTransport(t)
			boom := errors.New("boom")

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

			step("Connect",
				func() { tr.On("Connect", ctx).Return(out, nil) },
				func() { tr.On("Connect", ctx).Return(nil, boom) })
			step("WritePeerInfo",
				func() { out.On("WritePeerInfo", ctx, pouch.Info{}).Return(nil) },
				func() { out.On("WritePeerInfo", ctx, pouch.Info{}).Return(boom) })
			step("ReadBrokerCertificate",
				func() { out.On("ReadBrokerCertificate", ctx).Return([]byte("cert"), nil) },
				func() { out.On("ReadBrokerCertificate", ctx).Return(nil, boom) })

			if tc.sessOpened {
				out.On("Close").Return(nil)
			}

			_, err := pouch.NewClient(tr, func() pouch.Info { return pouch.Info{} }).Begin(ctx)
			require.ErrorIs(t, err, boom)          // the underlying error propagates
			require.ErrorContains(t, err, tc.wrap) // wrapped with this step's context
		})
	}
}
