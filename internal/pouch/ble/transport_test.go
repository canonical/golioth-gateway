package ble

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// connWithPouchService returns a fakeConn that discovers a full Pouch service.
func connWithPouchService() *fakeConn {
	chars := allChars()
	var list []characteristic
	for _, c := range chars {
		list = append(list, c)
	}
	conn := newFakeConn()
	conn.services = []gattService{&fakeService{uuid: serviceUUID, chars: list}}
	return conn
}

func TestListenStartScanFilter(t *testing.T) {
	sc := &fakeScanner{}
	tr := &BrokerTransport{adapter: sc, logger: slogDiscard(), peripheralMACs: []string{"AA:BB"}}
	_, err := tr.Listen(context.Background())
	require.NoError(t, err)
	assert.Equal(t, serviceUUID, sc.filter.ServiceUUID)
	assert.Equal(t, []string{"AA:BB"}, sc.filter.PeripheralMACs)
	assert.Equal(t, []string{"RSSI", "ServiceData"}, sc.filter.ReconnectTriggers)
	require.NotNil(t, sc.filter.ServiceDataAccept)
	assert.True(t, sc.filter.ServiceDataAccept([]byte{0x00, advFlagSyncRequest}))
}

func TestListenOnConnect(t *testing.T) {
	tests := []struct {
		name        string
		conn        func() *fakeConn // the connecting peer
		cancelFirst bool             // cancel ctx before onConnect (no consumer)
		wantSession bool             // a session is emitted on the channel
	}{
		{
			name:        "emits session on full Pouch service",
			conn:        connWithPouchService,
			wantSession: true,
		},
		{
			// No consumer on ch; handleConnection should bail and disconnect.
			name:        "context cancel before accept disconnects",
			conn:        connWithPouchService,
			cancelFirst: true,
		},
		{
			name: "session create failure disconnects",
			conn: newFakeConn, // no services -> newIncomingSession fails
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sc := &fakeScanner{}
			tr := &BrokerTransport{adapter: sc, logger: slogDiscard()}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ch, err := tr.Listen(ctx)
			require.NoError(t, err)

			if tc.cancelFirst {
				cancel()
			}
			conn := tc.conn()
			sc.onConnect(conn)

			if tc.wantSession {
				select {
				case sess := <-ch:
					// ch is typed <-chan pouch.IncomingSession, so a non-nil
					// receive is already a valid session.
					require.NotNil(t, sess)
				case <-time.After(time.Second):
					t.Fatal("expected a session on connect")
				}
				return
			}
			require.Eventually(t, func() bool { return conn.disconnectCount() > 0 }, time.Second, time.Millisecond)
		})
	}
}

func TestListenStopsScanOnContextCancel(t *testing.T) {
	sc := &fakeScanner{}
	tr := &BrokerTransport{adapter: sc, logger: slogDiscard()}
	ctx, cancel := context.WithCancel(context.Background())
	_, err := tr.Listen(ctx)
	require.NoError(t, err)

	cancel()
	require.Eventually(t, func() bool { return sc.stopCount() > 0 }, time.Second, time.Millisecond)
}

func TestListenClosesChannelOnContextCancel(t *testing.T) {
	sc := &fakeScanner{}
	tr := &BrokerTransport{adapter: sc, logger: slogDiscard()}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := tr.Listen(ctx)
	require.NoError(t, err)

	cancel()

	select {
	case _, ok := <-ch:
		assert.False(t, ok, "channel should be closed, not deliver a value")
	case <-time.After(time.Second):
		t.Fatal("channel was not closed after context cancellation")
	}
}

// TestListenCloseRaceWithInflightConnect fires a connection at the same moment
// as cancellation, with a live consumer draining the channel. The close must
// not race a send (no send-on-closed panic) for any interleaving, and the
// consumer must observe the close. Run under -race.
func TestListenCloseRaceWithInflightConnect(t *testing.T) {
	sc := &fakeScanner{}
	tr := &BrokerTransport{adapter: sc, logger: slogDiscard()}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := tr.Listen(ctx)
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ch { //nolint:revive // drain until close
		}
	}()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); sc.onConnect(connWithPouchService()) }()
	go func() { defer wg.Done(); cancel() }()
	wg.Wait()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("consumer did not observe channel close")
	}
}

// TestListenDisconnectsConnectAfterShutdown locks in the shutdown contract: a
// peer that connects after draining has begun is disconnected rather than
// dropped. Waiting for the channel to close guarantees draining is set, so the
// connect deterministically takes the shutdown path.
func TestListenDisconnectsConnectAfterShutdown(t *testing.T) {
	sc := &fakeScanner{}
	tr := &BrokerTransport{adapter: sc, logger: slogDiscard()}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := tr.Listen(ctx)
	require.NoError(t, err)

	cancel()
	select {
	case _, ok := <-ch:
		require.False(t, ok, "channel should be closed")
	case <-time.After(time.Second):
		t.Fatal("channel was not closed after cancellation")
	}

	conn := connWithPouchService()
	sc.onConnect(conn)
	require.Eventually(t, func() bool { return conn.disconnectCount() > 0 }, time.Second, time.Millisecond)
}

func TestListenOnDisconnectHandler(t *testing.T) {
	sc := &fakeScanner{}
	tr := &BrokerTransport{adapter: sc, logger: slogDiscard()}
	_, err := tr.Listen(context.Background())
	require.NoError(t, err)

	// Smoke test: the disconnect handler is registered and logging it does not
	// panic (exercises the OnDisconnect path, which has no other observable).
	require.NotNil(t, sc.onDisconnect)
	sc.onDisconnect(newFakeConn(), errors.New("link lost"))
}
