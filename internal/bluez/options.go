package bluez

import "log/slog"

// AdapterOption configures an Adapter.
type AdapterOption func(*Adapter)

// WithSecurityLevel sets the required BLE security level for all connections.
func WithSecurityLevel(level SecurityLevel) AdapterOption {
	return func(a *Adapter) {
		a.securityLevel = level
	}
}

// WithPasskeyHandler sets the callback used to confirm passkeys during pairing.
// The handler receives the remote device and the passkey to confirm. Return
// true to confirm, false to reject.
//
// Use AutoConfirmPasskey for automatic confirmation with no user interaction.
// Note that auto-confirmation provides encryption but no MITM protection.
func WithPasskeyHandler(fn func(*Device, uint32) bool) AdapterOption {
	return func(a *Adapter) {
		a.passkey = fn
	}
}

// WithLogger sets the logger for the Adapter.
func WithLogger(logger *slog.Logger) AdapterOption {
	return func(a *Adapter) {
		a.logger = logger
	}
}
