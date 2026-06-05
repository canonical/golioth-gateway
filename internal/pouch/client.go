package pouch

import (
	"context"
	"fmt"
)

// Client originates Pouch sessions through a DeviceTransport. It satisfies
// UplinkHandler, so a Broker can forward incoming downstream pouches by
// driving the tail-half of a Client session upstream.
type Client struct {
	transport DeviceTransport
	info      func() Info
}

// NewClient constructs a Client. info is invoked at session-open time to
// produce the Info to present upstream.
func NewClient(t DeviceTransport, info func() Info) *Client {
	return &Client{transport: t, info: info}
}

// Begin connects to the upstream broker and runs the peer-info /
// broker-certificate preamble. The returned OutgoingSession is positioned
// at the device-cert phase: the caller's next call should be
// WriteDeviceCertificate.
func (c *Client) Begin(ctx context.Context) (OutgoingSession, error) {
	sess, err := c.transport.Connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := sess.WritePeerInfo(ctx, c.info()); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("write peer info: %w", err)
	}
	if _, err := sess.ReadBrokerCertificate(ctx); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("read broker certificate: %w", err)
	}
	return sess, nil
}
