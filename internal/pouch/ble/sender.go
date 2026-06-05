package ble

import (
	"fmt"
	"log/slog"
	"sync"
)

// sender transmits packetized data to a peripheral and handles per-packet ACK
// flow control. It is the send-side counterpart to receiver.
//
// Usage:
//
//  1. Subscribe to the characteristic notifications to receive ACKs.
//  2. Wire handleACK to the OnNotify callback.
//  3. Call start with the packetized payload — transmission begins immediately.
//  4. Each ACK from the peripheral advances the transfer by one packet.
//  5. After the last data packet is ACKed, sender writes a FIN packet and calls
//     onComplete. The peripheral does not ACK the FIN.
type sender struct {
	mu         sync.Mutex
	packets    [][]byte
	pos        int
	write      func([]byte) error
	onComplete func()
	onError    func(error)
	logger     *slog.Logger
}

// newSender creates a sender. write is called to transmit each packet.
// onComplete is called after the FIN packet has been written.
// onError is called on write failures or protocol errors.
func newSender(logger *slog.Logger, write func([]byte) error, onComplete func(), onError func(error)) *sender {
	return &sender{
		write:      write,
		onComplete: onComplete,
		onError:    onError,
		logger:     logger,
	}
}

// start begins the transfer by sending the first packet. Must be called after
// subscribing to the characteristic so that handleACK is already wired up.
func (s *sender) start(packets [][]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.packets = packets
	s.pos = 0
	if err := s.sendCurrent(); err != nil {
		s.onError(fmt.Errorf("sending first packet: %w", err))
	}
}

// handleACK processes one raw ACK notification received from the characteristic.
// Call this from the OnNotify callback.
func (s *sender) handleACK(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()

	a, err := parseACK(data)
	if err != nil {
		s.onError(fmt.Errorf("parsing ACK: %w", err))
		return
	}

	if a.isNACK() {
		s.logger.Debug("sender: NACK for packet, retransmitting", "packet", s.pos)
		if err := s.sendCurrent(); err != nil {
			s.onError(fmt.Errorf("retransmitting packet %d: %w", s.pos, err))
		}
		return
	}

	// Normal ACK: advance and send the next packet.
	s.pos++
	if s.pos < len(s.packets) {
		if err := s.sendCurrent(); err != nil {
			s.onError(fmt.Errorf("sending packet %d: %w", s.pos, err))
		}
	}
}

// sendCurrent transmits the packet at s.pos. If it is a FIN packet, calls
// onComplete. Must be called with s.mu held.
func (s *sender) sendCurrent() error {
	s.logger.Debug("sender: sending packet", "current", s.pos+1, "total", len(s.packets))
	pkt := s.packets[s.pos]
	if err := s.write(pkt); err != nil {
		return err
	}
	if isDataFIN(pkt) {
		s.onComplete()
	}
	return nil
}
