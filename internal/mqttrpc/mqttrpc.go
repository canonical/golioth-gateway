// Package mqttrpc implements a minimal correlation-data keyed request/response
// registry over MQTT 5.0. A caller registers a pending request keyed by a
// correlation identifier and waits on the returned channel; the receive side
// delivers the matching response by the same identifier.
package mqttrpc

import (
	"crypto/rand"
	"encoding/hex"
	"sync"

	"github.com/eclipse/paho.golang/paho"
)

// Response carries the payload and properties of a correlated MQTT response.
type Response struct {
	Payload    []byte
	Properties *paho.PublishProperties
}

// Client tracks in-flight requests keyed by their correlation identifier.
// It is safe for concurrent use.
type Client struct {
	mu      sync.Mutex
	pending map[string]chan Response
}

// New returns an empty Client ready for use.
func New() *Client {
	return &Client{pending: make(map[string]chan Response)}
}

// NewID returns a random hex correlation identifier.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Register records a pending request for id and returns a buffered channel on
// which the response will be delivered. The caller must call Cancel when done.
func (c *Client) Register(id string) <-chan Response {
	ch := make(chan Response, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	return ch
}

// Cancel removes a pending request. It is safe to call after Deliver.
func (c *Client) Cancel(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// Deliver routes resp to the caller waiting on id. It reports whether a
// pending request was found and delivered.
func (c *Client) Deliver(id string, resp Response) bool {
	c.mu.Lock()
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if !ok {
		return false
	}
	ch <- resp
	return true
}
