package pouch

import "github.com/fxamacker/cbor/v2"

// Info is the per-peer metadata exchanged at the start of every Pouch session.
// It tells the broker what the peer already knows so the broker (or the
// transport on its behalf) can decide whether wire-level optimizations apply,
// e.g., skipping a redundant broker-certificate push when the peer's SNR
// matches.
type Info struct {
	Flags         uint8  `cbor:"flags" json:"flags"`
	ServerCertSNR []byte `cbor:"server_cert_snr" json:"server_cert_snr"`
}

// EncodeInfo encodes Info to its CBOR wire form.
func EncodeInfo(i Info) ([]byte, error) {
	return cbor.Marshal(i)
}

// DecodeInfo decodes Info from its CBOR wire form.
func DecodeInfo(data []byte) (Info, error) {
	var i Info
	if err := cbor.Unmarshal(data, &i); err != nil {
		return Info{}, err
	}
	return i, nil
}
