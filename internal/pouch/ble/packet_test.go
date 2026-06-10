package ble

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePacket(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want packet
		err  error
	}{
		{"too short", []byte{0x01}, packet{}, errors.New("packet too short: 1 bytes")},
		{"empty", nil, packet{}, errors.New("packet too short: 0 bytes")},
		{
			"first packet with payload",
			[]byte{flagFirst, 0x00, 'h', 'i'},
			packet{IsFirst: true, Seq: 0x00, Payload: []byte("hi")},
			nil,
		},
		{
			"single packet first+last",
			[]byte{flagFirst | flagLast, 0x00, 'x'},
			packet{IsFirst: true, IsLast: true, Seq: 0x00, Payload: []byte("x")},
			nil,
		},
		{
			"middle packet empty payload",
			[]byte{0x00, 0x05},
			packet{Seq: 0x05, Payload: []byte{}},
			nil,
		},
		{
			"fin takes precedence over first/last",
			[]byte{flagFin | flagFirst | flagLast, codeACK},
			packet{IsFin: true, Code: codeACK},
			nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parsePacket(tt.data)
			if tt.err != nil {
				require.EqualError(t, err, tt.err.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseACK(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want ack
		err  error
	}{
		{"too short", []byte{0x00, 0x01}, ack{}, errors.New("ack too short: 2 bytes")},
		{"ack", []byte{codeACK, 0x03, 0x04}, ack{Code: codeACK, Seq: 0x03, Window: 0x04}, nil},
		{"nack unknown", []byte{0x01, 0x03, 0x04}, ack{Code: 0x01, Seq: 0x03, Window: 0x04}, nil},
		{"extra bytes ignored", []byte{codeACK, 0x03, 0x04, 0xFF, 0xFF}, ack{Code: codeACK, Seq: 0x03, Window: 0x04}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseACK(tt.data)
			if tt.err != nil {
				require.EqualError(t, err, tt.err.Error())
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestACKIsNACK(t *testing.T) {
	assert.False(t, ack{Code: codeACK}.isNACK())
	assert.True(t, ack{Code: 0x01}.isNACK())
	assert.True(t, ack{Code: 0x02}.isNACK())
}

func TestMakeACKRoundTrip(t *testing.T) {
	raw := makeACK(0x07, 0x04)
	assert.Equal(t, []byte{codeACK, 0x07, 0x04}, raw)
	got, err := parseACK(raw)
	require.NoError(t, err)
	assert.Equal(t, ack{Code: codeACK, Seq: 0x07, Window: 0x04}, got)
}

func TestIsDataFIN(t *testing.T) {
	// Guards on len >= 2.
	assert.False(t, isDataFIN([]byte{flagFin}))
	assert.True(t, isDataFIN([]byte{flagFin, codeACK}))
	assert.False(t, isDataFIN([]byte{flagFirst, 0x00}))
	// The defined ACK/NACK codes (0,1,2) never set the FIN bit in byte 0,
	// so isDataFIN does not misclassify a 3-byte ACK as a FIN.
	assert.False(t, isDataFIN(makeACK(0x00, 0x04)))
	assert.False(t, isDataFIN([]byte{0x01, 0x00, 0x04})) // NACK_UNKNOWN
	assert.False(t, isDataFIN([]byte{0x02, 0x00, 0x04})) // NACK_IDLE
}

func TestPacketizerChunkSize(t *testing.T) {
	// chunkSize = mtu - 3 (ATT) - 2 (header); floors at 1.
	assert.Equal(t, 13, newPacketizer(18).chunkSize)
	assert.Equal(t, 1, newPacketizer(5).chunkSize)
	assert.Equal(t, 1, newPacketizer(1).chunkSize)
}

func TestPacketizerEmptyData(t *testing.T) {
	_, err := newPacketizer(18).packets(nil)
	require.Error(t, err)
}

func TestPacketizerSinglePacket(t *testing.T) {
	// Data smaller than one chunk -> one data packet (First|Last) + FIN.
	pkts, err := newPacketizer(18).packets([]byte("hi"))
	require.NoError(t, err)
	require.Len(t, pkts, 2)
	assert.Equal(t, []byte{flagFirst | flagLast, 0x00, 'h', 'i'}, pkts[0])
	assert.Equal(t, []byte{flagFin, codeACK}, pkts[1])
}

func TestPacketizerExactMultipleNoTrailingChunk(t *testing.T) {
	// chunkSize 13, 26 bytes -> exactly 2 data packets, no empty trailing chunk.
	p := newPacketizer(18)
	data := make([]byte, 26)
	pkts, err := p.packets(data)
	require.NoError(t, err)
	require.Len(t, pkts, 3) // 2 data + FIN
	assert.Equal(t, flagFirst, pkts[0][0])
	assert.Equal(t, byte(0x00), pkts[0][1])
	assert.Equal(t, flagLast, pkts[1][0])
	assert.Equal(t, byte(0x01), pkts[1][1])
	assert.Equal(t, []byte{flagFin, codeACK}, pkts[2])
}

func TestPacketizerNPlusOneChunks(t *testing.T) {
	// chunkSize 13, 27 bytes -> 3 data packets (13+13+1) + FIN.
	pkts, err := newPacketizer(18).packets(make([]byte, 27))
	require.NoError(t, err)
	require.Len(t, pkts, 4)
	assert.Equal(t, flagFirst, pkts[0][0])
	assert.Equal(t, byte(0x00), pkts[1][0]) // middle: no flags
	assert.Equal(t, flagLast, pkts[2][0])
	assert.Len(t, pkts[2], headerSize+1)
}

func TestPacketizerSeqWraparound(t *testing.T) {
	// chunkSize 1, 300 bytes -> 300 data packets; seq byte wraps past 255.
	pkts, err := newPacketizer(5).packets(make([]byte, 300))
	require.NoError(t, err)
	require.Len(t, pkts, 301) // 300 data + FIN
	assert.Equal(t, byte(255), pkts[255][1])
	assert.Equal(t, byte(0), pkts[256][1]) // wrapped
	assert.Equal(t, []byte{flagFin, codeACK}, pkts[300])
}
