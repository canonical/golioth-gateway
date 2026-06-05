package ble

import (
	"errors"
	"fmt"
)

// Packet flags.
const (
	flagFirst byte = 0x01
	flagLast  byte = 0x02
	flagFin   byte = 0x04
)

// Receiver packet codes.
const codeACK byte = 0x00

// headerSize is the number of bytes prepended to each data packet: [flags, seq].
const headerSize = 2

// packet represents a parsed incoming packet from the MCU.
type packet struct {
	IsFirst bool
	IsLast  bool
	IsFin   bool
	Seq     byte
	Payload []byte
	Code    byte // only meaningful when IsFin is true
}

// ack represents a parsed acknowledgement from the MCU.
type ack struct {
	Code   byte
	Seq    byte
	Window byte
}

// isNACK returns true if the ACK is a negative acknowledgement.
func (a ack) isNACK() bool {
	return a.Code != codeACK
}

// isDataFIN returns true if the raw packet bytes represent a FIN packet
// (flags=0x04), as opposed to a 3-byte ACK message.
func isDataFIN(pkt []byte) bool {
	return len(pkt) >= 2 && pkt[0]&flagFin != 0
}

// parsePacket parses a raw BLE notification into a packet.
func parsePacket(data []byte) (packet, error) {
	if len(data) < 2 {
		return packet{}, fmt.Errorf("packet too short: %d bytes", len(data))
	}

	flags := data[0]

	if flags&flagFin != 0 {
		return packet{
			IsFin: true,
			Code:  data[1],
		}, nil
	}

	return packet{
		IsFirst: flags&flagFirst != 0,
		IsLast:  flags&flagLast != 0,
		Seq:     data[1],
		Payload: data[2:],
	}, nil
}

// parseACK parses a raw ACK from the MCU into an ack struct.
func parseACK(data []byte) (ack, error) {
	if len(data) < 3 {
		return ack{}, fmt.Errorf("ack too short: %d bytes", len(data))
	}

	return ack{
		Code:   data[0],
		Seq:    data[1],
		Window: data[2],
	}, nil
}

// makeACK encodes an ACK to send to the MCU.
func makeACK(seq, window byte) []byte {
	return []byte{codeACK, seq, window}
}

// packetizer splits data into BLE packets for transmission.
type packetizer struct {
	chunkSize int
}

// newPacketizer creates a packetizer that produces packets sized to fit the
// given ATT MTU. The chunk size accounts for ATT overhead (3 bytes) and the
// packet header (2 bytes).
func newPacketizer(mtu int) *packetizer {
	chunkSize := mtu - 3 - headerSize
	if chunkSize < 1 {
		chunkSize = 1
	}

	return &packetizer{chunkSize: chunkSize}
}

// packets splits data into a sequence of encoded packets ready for
// transmission, followed by a FIN packet. Returns an error if data is empty.
func (p *packetizer) packets(data []byte) ([][]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("packetizer: data must not be empty")
	}
	var chunks [][]byte
	for i := 0; i < len(data); i += p.chunkSize {
		end := i + p.chunkSize
		if end > len(data) {
			end = len(data)
		}
		chunks = append(chunks, data[i:end])
	}

	packets := make([][]byte, 0, len(chunks)+1)
	for i, chunk := range chunks {
		var flags byte
		if i == 0 {
			flags |= flagFirst
		}
		if i == len(chunks)-1 {
			flags |= flagLast
		}

		pkt := make([]byte, headerSize+len(chunk))
		pkt[0] = flags
		pkt[1] = byte(i)
		copy(pkt[2:], chunk)
		packets = append(packets, pkt)
	}

	// Append FIN.
	packets = append(packets, []byte{flagFin, codeACK})

	return packets, nil
}
