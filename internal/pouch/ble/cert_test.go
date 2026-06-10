package ble

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCertDER(t *testing.T) {
	c := makeTestCert(t, 42)

	t.Run("from PEM", func(t *testing.T) {
		der, err := certDER(c.PEM)
		require.NoError(t, err)
		assert.Equal(t, c.DER, der)
	})

	t.Run("DER passthrough", func(t *testing.T) {
		// No PEM header -> returned unchanged.
		der, err := certDER(c.DER)
		require.NoError(t, err)
		assert.Equal(t, c.DER, der)
	})
}

func TestCertSNR(t *testing.T) {
	c := makeTestCert(t, 42)

	t.Run("from PEM", func(t *testing.T) {
		snr, err := certSNR(c.PEM)
		require.NoError(t, err)
		assert.Equal(t, c.SNR, snr)
	})

	t.Run("from DER", func(t *testing.T) {
		snr, err := certSNR(c.DER)
		require.NoError(t, err)
		assert.Equal(t, c.SNR, snr)
	})

	t.Run("invalid DER", func(t *testing.T) {
		_, err := certSNR([]byte{0x01, 0x02, 0x03})
		require.Error(t, err)
	})

	t.Run("garbage PEM", func(t *testing.T) {
		bad := []byte("-----BEGIN CERTIFICATE-----\nQUJD\n-----END CERTIFICATE-----\n")
		_, err := certSNR(bad)
		require.Error(t, err)
	})
}
