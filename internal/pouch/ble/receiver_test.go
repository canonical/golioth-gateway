package ble

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// receiverHarness records ACK writes and completion payloads.
type receiverHarness struct {
	sends     [][]byte
	completed [][]byte
	sendErr   error
}

func (h *receiverHarness) send(p []byte) error {
	h.sends = append(h.sends, append([]byte(nil), p...))
	return h.sendErr
}
func (h *receiverHarness) onComplete(payload []byte) {
	h.completed = append(h.completed, payload)
}

func newTestReceiver(h *receiverHarness) *receiver {
	return newReceiver(0x04, h.send, h.onComplete)
}

func TestReceiverCurrentACK(t *testing.T) {
	r := newTestReceiver(&receiverHarness{})
	// Before any data: last in-order seq is 0xFF, window 0x04.
	assert.Equal(t, makeACK(0xFF, 0x04), r.currentACK())
}

func TestReceiverSeqWraparound(t *testing.T) {
	// 300 single-byte chunks: the seq byte wraps 255 -> 0 mid-stream. The
	// receiver must accept the wrapped seq as in-order and reassemble all
	// 300 bytes.
	overflowSize := 300
	window := byte(0x04)
	h := &receiverHarness{}
	r := newTestReceiver(h)

	data := make([]byte, overflowSize)
	for i := range data {
		data[i] = byte(i)
	}
	pkts, err := newPacketizer(5).packets(data) // chunkSize 1
	require.NoError(t, err)
	for _, p := range pkts {
		require.NoError(t, r.receive(p))
	}

	require.Len(t, h.completed, 1)
	assert.Equal(t, data, h.completed[0])
	require.Len(t, h.sends, overflowSize)
	assert.Equal(t, makeACK(0xFF, window), h.sends[255])
	assert.Equal(t, makeACK(0x00, window), h.sends[256])
}

func TestReceiver(t *testing.T) {
	ack0 := makeACK(0x00, 0x04)
	ack1 := makeACK(0x01, 0x04)
	writeErr := errors.New("write failed")

	tests := []struct {
		name          string
		sendErr       error    // if set, every ACK write fails
		recvs         [][]byte // receive() inputs fed in order
		wantSends     [][]byte // exact, full ACK-write sequence
		wantCompleted [][]byte // payloads passed to onComplete, in order
		wantErr       error    // error a receive() returns (nil = none)
	}{
		{
			name:      "first in order ACKs seq 0",
			recvs:     [][]byte{{flagFirst, 0x00, 'h', 'i'}},
			wantSends: [][]byte{ack0},
		},
		{
			name:      "out of order re-ACKs last in order",
			recvs:     [][]byte{{flagFirst, 0x00, 'a'}, {0x00, 0x05, 'z'}},
			wantSends: [][]byte{ack0, ack0}, // re-ACK last in-order (0)
		},
		{
			name:      "duplicate re-ACKs",
			recvs:     [][]byte{{flagFirst, 0x00, 'a'}, {flagFirst, 0x00, 'a'}},
			wantSends: [][]byte{ack0, ack0},
		},
		{
			name:          "reassembles and completes",
			recvs:         [][]byte{{flagFirst, 0x00, 'h', 'e'}, {flagLast, 0x01, 'y'}, {flagFin, codeACK}},
			wantSends:     [][]byte{ack0, ack1}, // FIN is not ACKed
			wantCompleted: [][]byte{[]byte("hey")},
		},
		{
			name:          "FIN before data completes nil",
			recvs:         [][]byte{{flagFin, codeACK}},
			wantCompleted: [][]byte{nil},
		},
		{
			name:      "empty payload in order still ACKs",
			recvs:     [][]byte{{flagFirst, 0x00}}, // no payload bytes
			wantSends: [][]byte{ack0},
		},
		{
			name:      "send error propagates",
			sendErr:   writeErr,
			recvs:     [][]byte{{flagFirst, 0x00, 'a'}},
			wantSends: [][]byte{ack0}, // recorded before the write returns err
			wantErr:   writeErr,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := &receiverHarness{sendErr: tc.sendErr}
			r := newTestReceiver(h)
			var err error
			for _, in := range tc.recvs {
				if err = r.receive(in); err != nil {
					break
				}
			}
			if tc.wantErr != nil {
				require.EqualError(t, err, tc.wantErr.Error())
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantSends, h.sends)
			assert.Equal(t, tc.wantCompleted, h.completed)
		})
	}
}
