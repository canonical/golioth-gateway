package ble

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/canonical/golioth-gateway/internal/bluez"
)

// testCert is a generated certificate in both encodings plus its serial bytes.
type testCert struct {
	PEM []byte
	DER []byte
	SNR []byte
}

// makeTestCert generates a self-signed ECDSA cert with the given serial number.
func makeTestCert(t *testing.T, serial int64) testCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generating key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: "Test Leaf"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("creating cert: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return testCert{PEM: pemBytes, DER: der, SNR: big.NewInt(serial).Bytes()}
}

func slogDiscard() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeChar is a controllable characteristic. Writes are recorded; notifications
// are injected by the test via notify().
type fakeChar struct {
	uuid         bluez.UUID
	mu           sync.Mutex
	writes       [][]byte
	onNotify     func([]byte)
	subscribed   int
	unsubscribed int
	unsubCtxErr  error // ctx.Err() observed at Unsubscribe time
	subErr       error
	writeErr     error
	onWrite      func([]byte) error // optional hook, runs after recording
	mtu          int                // negotiated ATT MTU to report
	mtuErr       error              // if set, MTU returns this error
}

func (c *fakeChar) UUID() bluez.UUID { return c.uuid }

func (c *fakeChar) MTU(_ context.Context) (int, error) {
	if c.mtuErr != nil {
		return 0, c.mtuErr
	}
	return c.mtu, nil
}

func (c *fakeChar) Write(_ context.Context, data []byte) error {
	c.mu.Lock()
	c.writes = append(c.writes, append([]byte(nil), data...))
	hook := c.onWrite
	err := c.writeErr
	c.mu.Unlock()
	if hook != nil {
		if hookErr := hook(data); hookErr != nil {
			return hookErr
		}
	}
	return err
}

func (c *fakeChar) OnNotify(fn func([]byte)) {
	c.mu.Lock()
	c.onNotify = fn
	c.mu.Unlock()
}

func (c *fakeChar) Subscribe(_ context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.subscribed++
	return c.subErr
}

func (c *fakeChar) Unsubscribe(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unsubscribed++
	c.unsubCtxErr = ctx.Err()
	return nil
}

// notify delivers a notification to the registered handler.
func (c *fakeChar) notify(data []byte) {
	c.mu.Lock()
	fn := c.onNotify
	c.mu.Unlock()
	if fn != nil {
		fn(data)
	}
}

func (c *fakeChar) writeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.writes)
}

// fakeService implements gattService.
type fakeService struct {
	uuid  bluez.UUID
	chars []characteristic
	err   error
}

func (s *fakeService) UUID() bluez.UUID { return s.uuid }
func (s *fakeService) DiscoverCharacteristics(_ context.Context) ([]characteristic, error) {
	return s.chars, s.err
}

// fakeConn implements connection.
type fakeConn struct {
	addr             string
	services         []gattService
	servicesErr      error
	done             chan struct{}
	disconnects      atomic.Int32
	disconnectCtxErr error // ctx.Err() observed at the last Disconnect
}

func newFakeConn() *fakeConn {
	return &fakeConn{addr: "AA:BB:CC:DD:EE:FF", done: make(chan struct{})}
}
func (c *fakeConn) Address() string       { return c.addr }
func (c *fakeConn) Done() <-chan struct{} { return c.done }
func (c *fakeConn) Disconnect(ctx context.Context) error {
	c.disconnects.Add(1)
	c.disconnectCtxErr = ctx.Err()
	return nil
}
func (c *fakeConn) disconnectCount() int { return int(c.disconnects.Load()) }
func (c *fakeConn) DiscoverServices(_ context.Context) ([]gattService, error) {
	return c.services, c.servicesErr
}

// allChars builds the five required Pouch characteristics keyed by UUID.
func allChars() map[bluez.UUID]*fakeChar {
	return map[bluez.UUID]*fakeChar{
		infoUUID:       {uuid: infoUUID},
		serverCertUUID: {uuid: serverCertUUID},
		uplinkUUID:     {uuid: uplinkUUID},
		downlinkUUID:   {uuid: downlinkUUID},
		deviceCertUUID: {uuid: deviceCertUUID},
	}
}

// fakeScanner implements scanner, capturing callbacks and the scan filter.
type fakeScanner struct {
	onConnect    func(connection)
	onDisconnect func(connection, error)
	filter       bluez.ScanFilter
	startErr     error
	stopped      atomic.Int32
}

func (a *fakeScanner) OnConnect(fn func(connection))           { a.onConnect = fn }
func (a *fakeScanner) OnDisconnect(fn func(connection, error)) { a.onDisconnect = fn }
func (a *fakeScanner) StartScan(_ context.Context, filter bluez.ScanFilter) error {
	a.filter = filter
	return a.startErr
}
func (a *fakeScanner) StopScan(_ context.Context) error { a.stopped.Add(1); return nil }
func (a *fakeScanner) stopCount() int                   { return int(a.stopped.Load()) }
