package ble

import (
	"crypto/x509"
	"encoding/pem"
)

// certDER returns the DER bytes from a PEM- or DER-encoded certificate.
func certDER(certBytes []byte) ([]byte, error) {
	if block, _ := pem.Decode(certBytes); block != nil {
		return block.Bytes, nil
	}
	return certBytes, nil
}

// certSNR extracts the X.509 serial number bytes from a PEM- or DER-encoded
// certificate. Used by the BrokerTransport to decide whether the peer
// already has the broker's current certificate.
func certSNR(certBytes []byte) ([]byte, error) {
	der, err := certDER(certBytes)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return cert.SerialNumber.Bytes(), nil
}
