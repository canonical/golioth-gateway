package ble

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// senderHarness records sender callbacks.
type senderHarness struct {
	writes   [][]byte
	complete int
	errs     []error
	writeErr error // if set, every write returns this
}

func (h *senderHarness) write(p []byte) error {
	h.writes = append(h.writes, append([]byte(nil), p...))
	return h.writeErr
}
func (h *senderHarness) onComplete()     { h.complete++ }
func (h *senderHarness) onError(e error) { h.errs = append(h.errs, e) }

func newTestSender(h *senderHarness) *sender {
	return newSender(slog.Default(), h.write, h.onComplete, h.onError)
}

func TestSenderSeqWraparound(t *testing.T) {
	// 300 single-byte chunks: the seq byte wraps 255 -> 0 mid-stream. The
	// sender must drive all 300 data packets plus the FIN, completing once,
	// and emit the wrapped seq bytes on the wire in order.
	overflowSize := 300
	window := byte(0x04)
	sequenceIndex := 1
	data := make([]byte, overflowSize)
	for i := range data {
		data[i] = byte(i)
	}
	pkts, err := newPacketizer(5).packets(data) // chunkSize 1
	require.NoError(t, err)

	h := &senderHarness{}
	s := newTestSender(h)
	s.start(pkts)
	for i := range overflowSize {
		s.handleACK(makeACK(byte(i), window))
	}

	require.Equal(t, 1, h.complete)
	assert.Empty(t, h.errs)
	require.Len(t, h.writes, overflowSize+1) // 300 data packets + FIN
	assert.Equal(t, byte(0xFF), h.writes[255][sequenceIndex])
	assert.Equal(t, byte(0x00), h.writes[256][sequenceIndex])
	assert.True(t, isDataFIN(h.writes[overflowSize]))
}

func TestSender(t *testing.T) {
	var (
		single = []byte{flagFirst | flagLast, 0x00, 'x'}
		first  = []byte{flagFirst, 0x00, 'a'}
		last   = []byte{flagLast, 0x01, 'b'}
		fin    = []byte{flagFin, codeACK}
	)

	tests := []struct {
		name       string
		packets    [][]byte
		writeErr   error    // if set, every write fails
		acks       [][]byte // handleACK inputs fed in order after start
		wantWrites [][]byte // exact, full write sequence
		wantDone   int      // onComplete call count
		wantErr    error    // error passed to onError (nil = none)
	}{
		{
			name:       "sends first on start",
			packets:    [][]byte{single, fin},
			wantWrites: [][]byte{single},
		},
		{
			name:       "advances on ACK through FIN",
			packets:    [][]byte{first, last, fin},
			acks:       [][]byte{makeACK(0x00, 0x04), makeACK(0x01, 0x04)},
			wantWrites: [][]byte{first, last, fin},
			wantDone:   1,
		},
		{
			name:       "extra ACK after FIN is a no-op",
			packets:    [][]byte{single, fin},
			acks:       [][]byte{makeACK(0x00, 0x04), makeACK(0x00, 0x04)},
			wantWrites: [][]byte{single, fin},
			wantDone:   1,
		},
		{
			name:       "parse error reports onError",
			packets:    [][]byte{single, fin},
			acks:       [][]byte{{0x00}}, // too short to parse
			wantWrites: [][]byte{single},
			wantErr:    errors.New("parsing ACK: ack too short: 1 bytes"),
		},
		{
			name:       "write error reports onError",
			packets:    [][]byte{single, fin},
			writeErr:   errors.New("boom"),
			wantWrites: [][]byte{single}, // recorded before the write returns err
			wantErr:    errors.New("sending first packet: boom"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &senderHarness{writeErr: tt.writeErr}
			s := newTestSender(h)
			s.start(tt.packets)
			for _, a := range tt.acks {
				s.handleACK(a)
			}
			assert.Equal(t, tt.wantWrites, h.writes)
			assert.Equal(t, tt.wantDone, h.complete)
			if tt.wantErr != nil {
				require.Len(t, h.errs, 1)
				assert.EqualError(t, h.errs[0], tt.wantErr.Error())
			} else {
				assert.Empty(t, h.errs)
			}
		})
	}
}
