package pouch_test

import (
	"testing"

	"github.com/canonical/golioth-gateway/internal/pouch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInfoRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		in   pouch.Info
	}{
		{"zero value", pouch.Info{}},
		{"flags only", pouch.Info{Flags: 0x01}},
		{"with SNR", pouch.Info{Flags: 0x01, ServerCertSNR: []byte{0xDE, 0xAD}}},
		{"empty SNR slice", pouch.Info{ServerCertSNR: []byte{}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enc, err := pouch.EncodeInfo(tt.in)
			require.NoError(t, err)
			got, err := pouch.DecodeInfo(enc)
			require.NoError(t, err)
			assert.Equal(t, tt.in.Flags, got.Flags)
			assert.Equal(t, tt.in.ServerCertSNR, got.ServerCertSNR)
		})
	}
}

func TestDecodeInfoGarbage(t *testing.T) {
	_, err := pouch.DecodeInfo([]byte{0xFF, 0xFF, 0xFF})
	require.Error(t, err)
}
