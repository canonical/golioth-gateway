package pouch

import "context"

// BrokerCertificateSource provides the broker's current certificate to
// present to peers during session establishment.
type BrokerCertificateSource interface {
	Certificate(ctx context.Context) ([]byte, error)
}

// UplinkHandler decides how a broker treats the encrypted-payload portion
// of an incoming pouch. Begin starts a per-pouch upstream session and
// returns it ready for the device-cert / uplink / downlink phase: any
// preamble (peer info, broker certificate) the implementation needs has
// already been completed.
//
// The Broker calls only the tail-half of the returned OutgoingSession:
//
//	WriteDeviceCertificate → WriteUplink → ReadDownlink → Close
//
// Implementations are either:
//   - a Client, returning a real upstream OutgoingSession from a
//     DeviceTransport, or
//   - a Terminator, returning a local OutgoingSession that decrypts the
//     uplink, runs application logic, and serves the downlink from
//     ReadDownlink.
type UplinkHandler interface {
	Begin(ctx context.Context) (OutgoingSession, error)
}
