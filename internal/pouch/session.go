package pouch

import "context"

// IncomingSession is the broker's handle on one Pouch exchange with a peer.
//
// The Broker calls these methods in a fixed order:
//
//	ReadPeerInfo → WriteBrokerCertificate → ReadDeviceCertificate →
//	ReadUplink → WriteDownlink → Close
//
// Each method represents a protocol verb, not a wire-level operation.
// Transports may optimize the wire — e.g., skip writing a broker certificate
// the peer already has, based on the SNR in PeerInfo, or skip writing an
// empty downlink — but the Broker always invokes every verb.
type IncomingSession interface {
	ReadPeerInfo(ctx context.Context) (Info, error)
	WriteBrokerCertificate(ctx context.Context, cert []byte) error
	ReadDeviceCertificate(ctx context.Context) ([]byte, error)
	ReadUplink(ctx context.Context) ([]byte, error)
	WriteDownlink(ctx context.Context, payload []byte) error
	Close() error
}

// OutgoingSession is the client's handle on one Pouch exchange with an
// upstream broker. Mirror image of IncomingSession; the Client calls these
// methods in the order:
//
//	WritePeerInfo → ReadBrokerCertificate → WriteDeviceCertificate →
//	WriteUplink → ReadDownlink → Close
type OutgoingSession interface {
	WritePeerInfo(ctx context.Context, info Info) error
	ReadBrokerCertificate(ctx context.Context) ([]byte, error)
	WriteDeviceCertificate(ctx context.Context, cert []byte) error
	WriteUplink(ctx context.Context, payload []byte) error
	ReadDownlink(ctx context.Context) ([]byte, error)
	Close() error
}
