package ble

import "sync"

// receiver reassembles packetized data arriving from a peripheral sender and
// sends ACKs back to drive the sender's sliding window.
type receiver struct {
	mu           sync.Mutex
	window       byte
	lastReceived byte
	buf          []byte
	send         func([]byte) error
	onComplete   func([]byte)
}

// newReceiver creates a receiver. window is the number of in-flight packets to
// advertise. send is called to write (N)ACK bytes back to the characteristic.
// onComplete is called with the fully reassembled payload when the FIN arrives.
func newReceiver(window byte, send func([]byte) error, onComplete func([]byte)) *receiver {
	return &receiver{
		window:       window,
		lastReceived: 0xFF, // matches peripheral's initial last_received
		send:         send,
		onComplete:   onComplete,
	}
}

// currentACK returns the ACK for the receiver's current state: last in-order
// seq (0xFF before any data) and the offered window. Sent on open and
// retransmitted until the transfer completes.
func (r *receiver) currentACK() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return makeACK(r.lastReceived, r.window)
}

// receive processes one raw notification from the characteristic.
func (r *receiver) receive(data []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	pkt, err := parsePacket(data)
	if err != nil {
		return err
	}

	if pkt.IsFin {
		if pkt.Code == codeACK {
			payload := r.buf
			r.buf = nil
			r.lastReceived = 0xFF
			r.onComplete(payload)
		}
		return nil
	}

	expected := byte((uint16(r.lastReceived) + 1) % 256)
	if pkt.Seq != expected {
		// Per spec: re-ACK the last in-order seq on out-of-order. Recovery
		// (or eventual teardown) is driven by the session-layer timers.
		return r.send(makeACK(r.lastReceived, r.window))
	}

	r.buf = append(r.buf, pkt.Payload...)
	r.lastReceived = pkt.Seq

	return r.send(makeACK(pkt.Seq, r.window))
}
