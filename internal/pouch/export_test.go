package pouch

import "context"

// Handle exposes the unexported per-session handler so tests can drive a
// single session synchronously, without going through Serve's goroutine.
func (b *Broker) Handle(ctx context.Context, s IncomingSession) error {
	return b.handle(ctx, s)
}
