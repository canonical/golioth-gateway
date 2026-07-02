package mqttrpc

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewID_UniqueHex(t *testing.T) {
	seen := make(map[string]struct{})
	for i := 0; i < 1000; i++ {
		id := NewID()
		assert.Len(t, id, 32, "id should be 16 bytes hex-encoded")
		_, dup := seen[id]
		require.False(t, dup, "NewID returned a duplicate: %s", id)
		seen[id] = struct{}{}
	}
}

func TestDeliver_Success(t *testing.T) {
	c := New()
	ch := c.Register("id-1")

	delivered := c.Deliver("id-1", Response{Payload: []byte("ok")})
	assert.True(t, delivered)

	resp := <-ch
	assert.Equal(t, []byte("ok"), resp.Payload)
}

func TestDeliver_UnknownID(t *testing.T) {
	c := New()
	delivered := c.Deliver("missing", Response{Payload: []byte("x")})
	assert.False(t, delivered)
}

func TestDeliver_AfterCancel(t *testing.T) {
	c := New()
	c.Register("id-1")
	c.Cancel("id-1")

	// Delivering after Cancel must report no pending request and must not
	// block or panic.
	delivered := c.Deliver("id-1", Response{Payload: []byte("late")})
	assert.False(t, delivered)
}

func TestCancel_AfterDeliver(t *testing.T) {
	c := New()
	ch := c.Register("id-1")

	require.True(t, c.Deliver("id-1", Response{Payload: []byte("ok")}))

	// Cancel after a successful Deliver must be a safe no-op.
	assert.NotPanics(t, func() { c.Cancel("id-1") })

	// The already-delivered response is still readable.
	resp := <-ch
	assert.Equal(t, []byte("ok"), resp.Payload)
}

func TestCancel_UnknownID(t *testing.T) {
	c := New()
	assert.NotPanics(t, func() { c.Cancel("missing") })
}

func TestDeliver_OnlyOnce(t *testing.T) {
	c := New()
	c.Register("id-1")

	assert.True(t, c.Deliver("id-1", Response{Payload: []byte("first")}))
	// A second delivery for the same id finds nothing pending.
	assert.False(t, c.Deliver("id-1", Response{Payload: []byte("second")}))
}

// TestConcurrent_DeliverAndCancel races Deliver against Cancel for the same id
// many times. Exactly one of them must "win" each round, and the operation
// must never block or panic. Run with -race to catch data races.
func TestConcurrent_DeliverAndCancel(t *testing.T) {
	const rounds = 1000
	c := New()

	for i := 0; i < rounds; i++ {
		ch := c.Register("id")

		var wg sync.WaitGroup
		wg.Add(2)

		var delivered bool
		go func() {
			defer wg.Done()
			delivered = c.Deliver("id", Response{Payload: []byte("payload")})
		}()
		go func() {
			defer wg.Done()
			c.Cancel("id")
		}()

		wg.Wait()

		// If Deliver won, the buffered channel holds exactly one response.
		if delivered {
			resp := <-ch
			assert.Equal(t, []byte("payload"), resp.Payload)
		}
	}
}

// TestConcurrent_IndependentIDs exercises many independent request lifecycles
// in parallel to surface map races between Register/Deliver/Cancel.
func TestConcurrent_IndependentIDs(t *testing.T) {
	const workers = 200
	c := New()

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(n int) {
			defer wg.Done()
			id := NewID()
			ch := c.Register(id)
			require.True(t, c.Deliver(id, Response{Payload: []byte("done")}))
			resp := <-ch
			assert.Equal(t, []byte("done"), resp.Payload)
			c.Cancel(id)
		}(i)
	}
	wg.Wait()
}
