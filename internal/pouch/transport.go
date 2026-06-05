package pouch

import "context"

// BrokerTransport accepts incoming Pouch sessions over some underlying medium
// (BLE, HTTP, etc). Implementations own the transport-specific details of
// session establishment, framing, and reliability — none of which the
// pouch core knows about.
type BrokerTransport interface {
	// Listen begins accepting sessions and returns a channel that yields
	// each one. The channel is closed when ctx is cancelled or the
	// transport encounters a fatal error.
	Listen(ctx context.Context) (<-chan IncomingSession, error)
}

// DeviceTransport opens outgoing Pouch sessions to a broker over some
// underlying medium.
type DeviceTransport interface {
	Connect(ctx context.Context) (OutgoingSession, error)
}
