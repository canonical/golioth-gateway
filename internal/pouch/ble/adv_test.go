package ble

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPouchSyncRequested(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    bool
	}{
		{"nil payload", nil, false},
		{"one byte too short", []byte{0x00}, false},
		{"sync bit set", []byte{0x00, advFlagSyncRequest}, true},
		{"sync bit clear", []byte{0x00, 0x00}, false},
		{"sync bit set among others", []byte{0x11, 0xFF}, true},
		{"version byte ignored", []byte{0xAB, 0x00}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, pouchSyncRequested(tt.payload))
		})
	}
}
