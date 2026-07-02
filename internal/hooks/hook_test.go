package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/eclipse/paho.golang/paho"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/canonical/connect-agent/internal/config"
	"github.com/canonical/connect-agent/internal/peercred"
	"github.com/canonical/connect-agent/internal/snapdclient"
)

var discardLog = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeOwner is a test stub for peercred.Owner that always identifies the
// caller as the snap "go".
func fakeOwner(_ int32) (peercred.Identity, error) {
	return peercred.Identity{Name: "go", IsSnap: true}, nil
}

// newTestHook returns a minimal Hook suitable for testing pure functions.
func newTestHook(t *testing.T, cfg config.Config) *Hook {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &Hook{
		HookBase:       mochi.HookBase{Log: discardLog},
		ctx:            ctx,
		cancel:         cancel,
		cfg:            cfg,
		deviceID:       "serial.model.brand",
		snapPublishers: make(map[string]snapPublisherEntry),
		publisherCache: make(map[string]publisherCacheEntry),
		ownerFn:        fakeOwner,
	}
}

// newBareHook returns a Hook with only the Log field set, for Init tests.
func newBareHook() *Hook {
	return &Hook{HookBase: mochi.HookBase{Log: discardLog}}
}

// initHookForBridge initialises a Hook with the given config, attaches it
// to a fresh local mochi server, and returns the hook ready for OnStarted.
func initHookForBridge(t *testing.T, cfg config.Config) *Hook {
	t.Helper()
	h := newBareHook()
	local := mochi.New(&mochi.Options{InlineClient: true})
	if err := h.Init(&HookOptions{Server: local, Cfg: cfg}); err != nil {
		t.Fatal(err)
	}
	return h
}

func defaultCfg() config.Config {
	return config.Config{AccountID: "account-uuid", Email: "fallback@example.com"}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeSnapdTransport(hasAssertions bool) http.RoundTripper {
	return roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		w.WriteHeader(http.StatusOK)
		if hasAssertions {
			_, _ = w.WriteString("type: account\naccount-id: abc123\nusername: testuser\n")
		}
		return w.Result(), nil
	})
}

// snapdEnvelope returns a RoundTripper that wraps result in a snapd JSON response.
func snapdEnvelope(statusCode int, result any) roundTripFunc {
	return func(_ *http.Request) (*http.Response, error) {
		resultJSON, _ := json.Marshal(result)
		body := fmt.Sprintf(`{"type":"sync","status-code":%d,"status":"OK","result":%s}`,
			statusCode, string(resultJSON))
		w := httptest.NewRecorder()
		w.WriteHeader(statusCode)
		_, _ = w.WriteString(body)
		return w.Result(), nil
	}
}

func mustParseURL(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		panic(err)
	}
	return u
}

// --- ID + Provides ---

func TestHookID(t *testing.T) {
	if got := (&Hook{}).ID(); got != "connect-agent" {
		t.Fatalf("ID() = %q, want %q", got, "connect-agent")
	}
}

func TestHookProvides(t *testing.T) {
	h := &Hook{}
	supported := []byte{
		mochi.OnConnectAuthenticate, mochi.OnDisconnect, mochi.OnSubscribe,
		mochi.OnACLCheck, mochi.OnPublish, mochi.OnPacketEncode,
		mochi.OnStarted, mochi.OnStopped,
	}
	for _, e := range supported {
		if !h.Provides(e) {
			t.Errorf("Provides(%d) = false, want true", e)
		}
	}
	if h.Provides(0xFF) {
		t.Error("Provides(0xFF) = true, want false")
	}
}

// --- accountNamespace ---

func TestAccountNamespace(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.Config
		want string
	}{
		{"uses AccountID", config.Config{AccountID: "acct", Email: "e@x.com"}, "acct"},
		{"falls back to Email", config.Config{Email: "e@x.com"}, "e@x.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHook(t, tt.cfg)
			if got := h.accountNamespace(); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// --- isAllowedPublishTopic ---

func TestIsAllowedPublishTopic(t *testing.T) {
	tests := []struct {
		name      string
		topic     string
		publisher string
		want      bool
	}{
		{"matching publisher", "/account/device/mypub/local", "mypub", true},
		{"wrong publisher", "/account/device/otherpub/local", "mypub", false},
		{"too short", "/account/device", "mypub", false},
		{"exact 3 levels", "/account/device/mypub", "mypub", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAllowedPublishTopic(tt.topic, tt.publisher); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// --- resolvePublishTopic ---

func TestResolvePublishTopic(t *testing.T) {
	h := newTestHook(t, defaultCfg())

	tests := []struct {
		name    string
		topic   string
		pub     string
		want    string
		wantErr bool
	}{
		{"empty topic", "", "pub", "", true},
		{"$-prefixed", "$SYS/broker", "pub", "", true},
		{"local rewritten", "metrics/cpu", "mypub",
			"/account-uuid/serial.model.brand/mypub/metrics/cpu", false},
		{"valid global unchanged", "/account-uuid/serial.model.brand/mypub/local", "mypub",
			"/account-uuid/serial.model.brand/mypub/local", false},
		{"global wrong publisher denied", "/account-uuid/serial.model.brand/otherpub/local", "mypub",
			"", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := h.resolvePublishTopic(tt.topic, tt.pub)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// --- resolveSubscribeTopic ---

func TestResolveSubscribeTopic(t *testing.T) {
	h := newTestHook(t, defaultCfg())
	// Prime cache so global-topic tests don't trigger snapd calls.
	h.publisherCache["serial.model.brand"] = publisherCacheEntry{known: false, checked: time.Now()}
	h.publisherCache["+"] = publisherCacheEntry{known: false, checked: time.Now()}

	tests := []struct {
		name  string
		topic string
		pub   string
		want  string
	}{
		{"empty", "", "pub", ErrorTopic},
		{"$-prefixed", "$SYS/broker", "pub", DeniedTopic},
		{"local rewritten", "metrics/#", "mypub", "/account-uuid/+/mypub/metrics/#"},
		{"valid global", "/account-uuid/serial.model.brand/mypub/local", "mypub",
			"/account-uuid/serial.model.brand/mypub/local"},
		{"global wrong publisher", "/account-uuid/serial.model.brand/otherpub/local", "mypub", DeniedTopic},
		{"cross-account global passthrough", "/other-account/+/local/gas", "mypub",
			"/other-account/+/local/gas"},
		{"global too short", "/single", "pub", DeniedTopic},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := h.resolveSubscribeTopic(tt.topic, tt.pub); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// --- isAllowedSubscription ---

func TestIsAllowedSubscription(t *testing.T) {
	tests := []struct {
		name  string
		topic string
		pub   string
		known bool
		want  bool
	}{
		{"valid", "/account-uuid/serial.model.brand/mypub/data", "mypub", false, true},
		{"same-account publisher mismatch denied", "/account-uuid/serial.model.brand/otherpub/data", "mypub", false, false},
		{"known account denied", "/account-uuid/serial.model.brand/mypub/local", "mypub", true, false},
		{"cross-account publisher mismatch allowed", "/other-account/+/local/gas", "mypub", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHook(t, defaultCfg())
			h.snapd = snapdclient.NewWithHTTPClient(&http.Client{
				Transport: fakeSnapdTransport(tt.known),
			})
			if got := h.isAllowedSubscription(tt.topic, tt.pub); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// --- snapPublisher ---

func TestSnapPublisher(t *testing.T) {
	h := newTestHook(t, defaultCfg())
	h.snapPublishers["client1"] = snapPublisherEntry{publisher: "mypublisher"}

	t.Run("found", func(t *testing.T) {
		got, err := h.snapPublisher("client1")
		if err != nil || got != "mypublisher" {
			t.Fatalf("got %q, err %v", got, err)
		}
	})

	t.Run("not found", func(t *testing.T) {
		if _, err := h.snapPublisher("unknown"); err == nil {
			t.Fatal("expected error")
		}
	})
}

// --- OnDisconnect ---

func TestOnDisconnect(t *testing.T) {
	t.Run("removes entry for matching client", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		cl := &mochi.Client{ID: "client1"}
		h.snapPublishers["client1"] = snapPublisherEntry{publisher: "pub", client: cl}
		h.OnDisconnect(cl, nil, false)
		if _, err := h.snapPublisher("client1"); err == nil {
			t.Fatal("expected publisher removed after disconnect")
		}
	})

	t.Run("does not remove entry for a different (newer) client", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		newCl := &mochi.Client{ID: "client1"}
		oldCl := &mochi.Client{ID: "client1"}
		h.snapPublishers["client1"] = snapPublisherEntry{publisher: "pub", client: newCl}
		h.OnDisconnect(oldCl, nil, false) // stale disconnect from old connection
		if _, err := h.snapPublisher("client1"); err != nil {
			t.Fatal("expected publisher preserved when newer client holds the entry")
		}
	})
}

// --- OnACLCheck ---

func TestOnACLCheck(t *testing.T) {
	h := newTestHook(t, defaultCfg())
	tests := []struct {
		name  string
		topic string
		write bool
		want  bool
	}{
		{"write always allowed", "any/topic", true, true},
		{"read ErrorTopic rejected", ErrorTopic, false, false},
		{"read DeniedTopic rejected", DeniedTopic, false, false},
		{"read normal allowed", "normal/topic", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := h.OnACLCheck(nil, tt.topic, tt.write); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// --- OnPacketEncode ---

func TestOnPacketEncode(t *testing.T) {
	h := newTestHook(t, defaultCfg())
	h.snapPublishers["client1"] = snapPublisherEntry{publisher: "mypub"}

	tests := []struct {
		name     string
		clientID string
		pktType  byte
		topic    string
		want     string
	}{
		{"non-publish passthrough", "client1", packets.Subscribe, "some/topic", "some/topic"},
		{"strips global prefix", "client1", packets.Publish,
			"/account-uuid/serial.model.brand/mypub/sensor/temp", "sensor/temp"},
		{"different device unchanged", "client1", packets.Publish,
			"/account-uuid/other-device/mypub/sensor/temp",
			"/account-uuid/other-device/mypub/sensor/temp"},
		{"too short unchanged", "client1", packets.Publish, "/short", "/short"},
		{"unknown client unchanged", "unknown", packets.Publish,
			"/account-uuid/serial.model.brand/mypub/sensor/temp",
			"/account-uuid/serial.model.brand/mypub/sensor/temp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cl := &mochi.Client{ID: tt.clientID}
			pk := packets.Packet{
				FixedHeader: packets.FixedHeader{Type: tt.pktType},
				TopicName:   tt.topic,
			}
			if got := h.OnPacketEncode(cl, pk); got.TopicName != tt.want {
				t.Fatalf("got %q, want %q", got.TopicName, tt.want)
			}
		})
	}
}

// --- Init ---

func TestInit(t *testing.T) {
	errorTests := []struct {
		name string
		arg  any
	}{
		{"invalid config type", "bad"},
		{"nil options", nil},
		{"nil server", &HookOptions{}},
	}
	for _, tt := range errorTests {
		t.Run(tt.name, func(t *testing.T) {
			if err := newBareHook().Init(tt.arg); err != mochi.ErrInvalidConfigType {
				t.Fatalf("got %v, want ErrInvalidConfigType", err)
			}
		})
	}

	t.Run("valid options", func(t *testing.T) {
		h := newBareHook()
		opts := &HookOptions{
			Server: mochi.New(nil),
			Cfg: config.Config{
				Endpoint:    "mqtt://localhost:1883",
				DeviceState: config.DeviceState{Serial: "s", Model: "m", Brand: "b", Macaroon: "test-macaroon"},
			},
		}
		if err := h.Init(opts); err != nil {
			t.Fatalf("Init: %v", err)
		}
		if h.deviceID != "s.m.b" {
			t.Fatalf("deviceID = %q, want %q", h.deviceID, "s.m.b")
		}
	})

	t.Run("invalid endpoint", func(t *testing.T) {
		opts := &HookOptions{
			Server: mochi.New(nil),
			Cfg: config.Config{
				Endpoint:    "://bad-url",
				DeviceState: config.DeviceState{Serial: "s", Model: "m", Brand: "b", Macaroon: "test-macaroon"},
			},
		}
		if err := newBareHook().Init(opts); err == nil {
			t.Fatal("expected error for invalid endpoint")
		}
	})
}

// --- isKnownAccount + lookupPublisherKnown ---

func TestIsKnownAccount(t *testing.T) {
	tests := []struct {
		name          string
		hasAssertions bool
		networkErr    bool
		want          bool
	}{
		{"found", true, false, true},
		{"not found", false, false, false},
		{"network error", false, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHook(t, defaultCfg())
			var transport http.RoundTripper
			if tt.networkErr {
				transport = roundTripFunc(func(_ *http.Request) (*http.Response, error) {
					return nil, fmt.Errorf("connection refused")
				})
			} else {
				transport = fakeSnapdTransport(tt.hasAssertions)
			}
			h.snapd = snapdclient.NewWithHTTPClient(&http.Client{Transport: transport})
			if got := h.isKnownAccount("publisher"); got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestLookupPublisherKnown(t *testing.T) {
	t.Run("cache miss", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.snapd = snapdclient.NewWithHTTPClient(&http.Client{Transport: fakeSnapdTransport(true)})
		if !h.lookupPublisherKnown("testuser") {
			t.Fatal("expected true")
		}
		h.publisherCacheMu.RLock()
		_, ok := h.publisherCache["testuser"]
		h.publisherCacheMu.RUnlock()
		if !ok {
			t.Fatal("expected cache entry")
		}
	})

	t.Run("cache hit", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.publisherCache["cached"] = publisherCacheEntry{known: true, checked: time.Now()}
		if !h.lookupPublisherKnown("cached") {
			t.Fatal("expected true from cache")
		}
	})

	t.Run("cache expired", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.snapd = snapdclient.NewWithHTTPClient(&http.Client{Transport: fakeSnapdTransport(false)})
		h.publisherCache["expired"] = publisherCacheEntry{
			known: true, checked: time.Now().Add(-2 * publisherCacheTTL),
		}
		if h.lookupPublisherKnown("expired") {
			t.Fatal("expected false after cache expired")
		}
	})
}

// --- OnSubscribe ---

func TestOnSubscribe(t *testing.T) {
	t.Run("unknown client", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		pk := packets.Packet{Filters: packets.Subscriptions{{Filter: "metrics/#"}}}
		got := h.OnSubscribe(&mochi.Client{ID: "unknown"}, pk)
		if got.Filters[0].Filter != ErrorTopic {
			t.Fatalf("got %q, want %q", got.Filters[0].Filter, ErrorTopic)
		}
	})

	t.Run("denied topic skips subscribe", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.snapPublishers["c1"] = snapPublisherEntry{publisher: "mypub"}
		pk := packets.Packet{Filters: packets.Subscriptions{{Filter: "$SYS/broker"}}}
		got := h.OnSubscribe(&mochi.Client{ID: "c1"}, pk)
		if got.Filters[0].Filter != DeniedTopic {
			t.Fatalf("got %q, want %q", got.Filters[0].Filter, DeniedTopic)
		}
	})
}

// --- OnPublish ---

func TestOnPublish(t *testing.T) {
	t.Run("inline client passthrough", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		cl := &mochi.Client{}
		cl.Net.Inline = true
		pk := packets.Packet{TopicName: "test/topic"}
		got, err := h.OnPublish(cl, pk)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.TopicName != "test/topic" {
			t.Fatalf("got %q, want %q", got.TopicName, "test/topic")
		}
	})

	t.Run("unknown client", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		if _, err := h.OnPublish(&mochi.Client{ID: "unknown"}, packets.Packet{TopicName: "t"}); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("topic resolution error", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.snapPublishers["c1"] = snapPublisherEntry{publisher: "mypub"}
		if _, err := h.OnPublish(&mochi.Client{ID: "c1"}, packets.Packet{TopicName: "$SYS/broker"}); err == nil {
			t.Fatal("expected error for $-prefixed topic")
		}
	})

	t.Run("invalid response topic returns error", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.snapPublishers["c1"] = snapPublisherEntry{publisher: "mypub"}
		pk := packets.Packet{
			TopicName:  "request/echo",
			Properties: packets.Properties{ResponseTopic: "$SYS/reply"},
		}
		if _, err := h.OnPublish(&mochi.Client{ID: "c1"}, pk); err == nil {
			t.Fatal("expected error for $-prefixed response topic")
		}
	})
}

// --- OnStopped ---

func TestOnStopped(t *testing.T) {
	h := newTestHook(t, defaultCfg())
	h.OnStopped()
	select {
	case <-h.ctx.Done():
	default:
		t.Fatal("expected context cancelled")
	}
}

// --- OnConnectAuthenticate ---

// unixConnPair creates a connected Unix socket pair and returns the
// server-side and client-side connections. Both are cleaned up at
// test end.
func unixConnPair(t *testing.T) (server, client net.Conn) {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "test.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() }) //nolint:errcheck

	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()

	cl, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { cl.Close() }) //nolint:errcheck

	srv := <-accepted
	if srv != nil {
		t.Cleanup(func() { srv.Close() }) //nolint:errcheck
	}
	return srv, cl
}

func TestOnConnectAuthenticate(t *testing.T) {
	t.Run("nil conn", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		cl := &mochi.Client{ID: "client1"}
		if h.OnConnectAuthenticate(cl, packets.Packet{}) {
			t.Fatal("expected false with nil conn")
		}
	})

	t.Run("FindSnap error", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.snapd = snapdclient.NewWithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return nil, fmt.Errorf("connection refused")
			}),
		})
		srv, _ := unixConnPair(t)
		cl := &mochi.Client{ID: "client2"}
		cl.Net.Conn = srv
		if h.OnConnectAuthenticate(cl, packets.Packet{}) {
			t.Fatal("expected false when FindSnap fails")
		}
	})

	t.Run("authenticated snap", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		h.snapd = snapdclient.NewWithHTTPClient(&http.Client{
			Transport: snapdEnvelope(http.StatusOK,
				snapdclient.SnapInfo{Name: "go", Publisher: snapdclient.SnapPublisher{Username: "canonical"}}),
		})
		srv, _ := unixConnPair(t)
		cl := &mochi.Client{ID: "client3"}
		cl.Net.Conn = srv
		if !h.OnConnectAuthenticate(cl, packets.Packet{}) {
			t.Fatal("expected true for valid snap")
		}
		pub, err := h.snapPublisher("client3")
		if err != nil || pub != "canonical" {
			t.Fatalf("publisher = %q, err = %v", pub, err)
		}
	})

	t.Run("sideloaded snap uses reserved local namespace", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		// Snap with no publisher info → reserved local namespace.
		h.snapd = snapdclient.NewWithHTTPClient(&http.Client{
			Transport: snapdEnvelope(http.StatusOK,
				snapdclient.SnapInfo{Name: "go", Publisher: snapdclient.SnapPublisher{}}),
		})
		srv, _ := unixConnPair(t)
		cl := &mochi.Client{ID: "client4"}
		cl.Net.Conn = srv
		if !h.OnConnectAuthenticate(cl, packets.Packet{}) {
			t.Fatal("expected true")
		}
		pub, _ := h.snapPublisher("client4")
		if pub != localPublisher {
			t.Fatalf("publisher = %q, want %q", pub, localPublisher)
		}
	})

	t.Run("store snap claiming reserved local namespace rejected", func(t *testing.T) {
		h := newTestHook(t, defaultCfg())
		// A confined snap whose store publisher resolves to the reserved
		// namespace must be rejected so it cannot be claimed from the store.
		h.snapd = snapdclient.NewWithHTTPClient(&http.Client{
			Transport: snapdEnvelope(http.StatusOK,
				snapdclient.SnapInfo{Name: "go", Publisher: snapdclient.SnapPublisher{Username: localPublisher}}),
		})
		srv, _ := unixConnPair(t)
		cl := &mochi.Client{ID: "client5"}
		cl.Net.Conn = srv
		if h.OnConnectAuthenticate(cl, packets.Packet{}) {
			t.Fatal("expected false when a store publisher uses the reserved local namespace")
		}
		if _, err := h.snapPublisher("client5"); err == nil {
			t.Fatal("expected no cached publisher for rejected connection")
		}
	})

	t.Run("owner error for dead process", func(t *testing.T) {
		python3, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 not available")
		}

		h := newTestHook(t, defaultCfg())
		h.ownerFn = peercred.Owner // use real impl for dead-process test
		sockPath := filepath.Join(t.TempDir(), "test.sock")
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close() //nolint:errcheck

		accepted := make(chan net.Conn, 1)
		go func() { c, _ := ln.Accept(); accepted <- c }()

		// Subprocess connects, sends a byte, then exits.
		cmd := exec.Command(python3, "-c",
			fmt.Sprintf(`import socket; s=socket.socket(socket.AF_UNIX); s.connect("%s"); s.send(b"x")`, sockPath))
		if err := cmd.Run(); err != nil {
			t.Skipf("subprocess failed: %v", err)
		}

		conn := <-accepted
		if conn == nil {
			t.Fatal("no connection accepted")
		}
		defer conn.Close() //nolint:errcheck

		// Subprocess has exited — /proc/<pid>/cgroup is gone.
		cl := &mochi.Client{ID: "dead"}
		cl.Net.Conn = conn
		if h.OnConnectAuthenticate(cl, packets.Packet{}) {
			t.Fatal("expected false for dead process")
		}
	})
}

// --- newRemoteClientConfig ---

func TestNewRemoteClientConfig(t *testing.T) {
	h := newTestHook(t, defaultCfg())
	h.server = mochi.New(&mochi.Options{InlineClient: true})
	cfg := h.newRemoteClientConfig(mustParseURL("mqtt://localhost:1883"), "test-macaroon")

	if cfg.KeepAlive != 20 {
		t.Fatalf("KeepAlive = %d, want 20", cfg.KeepAlive)
	}
	if len(cfg.ServerUrls) != 1 || cfg.ServerUrls[0].String() != "mqtt://localhost:1883" {
		t.Fatalf("unexpected ServerUrls: %v", cfg.ServerUrls)
	}
	if string(cfg.ConnectPassword) != "test-macaroon" {
		t.Fatalf("got password %q", string(cfg.ConnectPassword))
	}

	connectPacketTests := []struct {
		name string
		cp   *paho.Connect
	}{
		{"nil properties", &paho.Connect{}},
		{"existing properties", &paho.Connect{Properties: &paho.ConnectProperties{}}},
	}
	for _, tt := range connectPacketTests {
		t.Run("ConnectPacketBuilder/"+tt.name, func(t *testing.T) {
			result, err := cfg.ConnectPacketBuilder(tt.cp, mustParseURL("mqtt://localhost:1883"))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			var found bool
			for _, p := range result.Properties.User {
				if p.Key == "client-type" && p.Value == "device" {
					found = true
				}
			}
			if !found {
				t.Fatal("expected client-type user property")
			}
		})
	}

	t.Run("OnConnectionUp does not panic", func(t *testing.T) {
		cfg.OnConnectionUp(nil, nil)
	})

	t.Run("OnConnectError does not panic", func(t *testing.T) {
		cfg.OnConnectError(fmt.Errorf("test error"))
	})

	t.Run("OnClientError does not panic", func(t *testing.T) {
		cfg.OnClientError(fmt.Errorf("test error"))
	})

	t.Run("OnServerDisconnect does not panic", func(t *testing.T) {
		cfg.OnServerDisconnect(&paho.Disconnect{ReasonCode: 0})
	})

	t.Run("OnPublishReceived forwards to local server", func(t *testing.T) {
		handler := cfg.OnPublishReceived[0]
		ok, err := handler(paho.PublishReceived{
			Packet: &paho.Publish{
				Topic:   "test/topic",
				Payload: []byte("hello"),
				Properties: &paho.PublishProperties{
					ResponseTopic:   "reply/topic",
					CorrelationData: []byte("req-123"),
				},
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !ok {
			t.Fatal("expected true")
		}
	})

	t.Run("OnPublishReceived error", func(t *testing.T) {
		// Create a config where server doesn't have InlineClient enabled.
		h2 := newTestHook(t, defaultCfg())
		h2.server = mochi.New(nil) // InlineClient NOT set
		cfg2 := h2.newRemoteClientConfig(mustParseURL("mqtt://localhost:1883"), "test")
		handler := cfg2.OnPublishReceived[0]
		_, err := handler(paho.PublishReceived{
			Packet: &paho.Publish{Topic: "test", Payload: []byte("hello")},
		})
		if err == nil {
			t.Fatal("expected error when InlineClient not enabled")
		}
	})
}

func TestMochiPropsToPaho(t *testing.T) {
	mp := packets.Properties{
		ResponseTopic:         "reply/topic",
		CorrelationData:       []byte("req-123"),
		ContentType:           "application/json",
		PayloadFormat:         1,
		PayloadFormatFlag:     true,
		MessageExpiryInterval: 60,
		User: []packets.UserProperty{
			{Key: "k1", Val: "v1"},
		},
	}
	pp := mochiPropsToPaho(mp)

	if pp.ResponseTopic != "reply/topic" {
		t.Fatalf("ResponseTopic = %q", pp.ResponseTopic)
	}
	if string(pp.CorrelationData) != "req-123" {
		t.Fatalf("CorrelationData = %q", pp.CorrelationData)
	}
	if pp.ContentType != "application/json" {
		t.Fatalf("ContentType = %q", pp.ContentType)
	}
	if pp.PayloadFormat == nil || *pp.PayloadFormat != 1 {
		t.Fatalf("PayloadFormat = %v", pp.PayloadFormat)
	}
	if pp.MessageExpiry == nil || *pp.MessageExpiry != 60 {
		t.Fatalf("MessageExpiry = %v", pp.MessageExpiry)
	}
	if len(pp.User) != 1 || pp.User[0].Key != "k1" || pp.User[0].Value != "v1" {
		t.Fatalf("User = %v", pp.User)
	}
}

func TestPahoPropToMochi(t *testing.T) {
	t.Run("nil properties", func(t *testing.T) {
		mp := pahoPropToMochi(nil)
		if mp.ResponseTopic != "" {
			t.Fatal("expected empty ResponseTopic")
		}
	})

	t.Run("full properties", func(t *testing.T) {
		pp := &paho.PublishProperties{
			ResponseTopic:   "reply/topic",
			CorrelationData: []byte("req-123"),
			ContentType:     "application/json",
			PayloadFormat:   new(byte(1)),
			MessageExpiry:   new(uint32(60)),
			User:            paho.UserProperties{{Key: "k1", Value: "v1"}},
		}
		mp := pahoPropToMochi(pp)

		if mp.ResponseTopic != "reply/topic" {
			t.Fatalf("ResponseTopic = %q", mp.ResponseTopic)
		}
		if string(mp.CorrelationData) != "req-123" {
			t.Fatalf("CorrelationData = %q", mp.CorrelationData)
		}
		if mp.ContentType != "application/json" {
			t.Fatalf("ContentType = %q", mp.ContentType)
		}
		if !mp.PayloadFormatFlag || mp.PayloadFormat != 1 {
			t.Fatalf("PayloadFormat = %d, flag = %v", mp.PayloadFormat, mp.PayloadFormatFlag)
		}
		if mp.MessageExpiryInterval != 60 {
			t.Fatalf("MessageExpiryInterval = %d", mp.MessageExpiryInterval)
		}
		if len(mp.User) != 1 || mp.User[0].Key != "k1" || mp.User[0].Val != "v1" {
			t.Fatalf("User = %v", mp.User)
		}
	})
}

// --- Bridge integration ---

// allowAllHook is a mochi hook that accepts all authentication attempts and
// authorizes every topic. It provides OnACLCheck so the test broker actually
// grants subscriptions (returning a success SUBACK); without it mochi's default
// denies them with a Not Authorized reason code.
type allowAllHook struct{ mochi.HookBase }

func (a *allowAllHook) ID() string { return "allow-all" }
func (a *allowAllHook) Provides(b byte) bool {
	return b == mochi.OnConnectAuthenticate || b == mochi.OnACLCheck
}
func (a *allowAllHook) OnConnectAuthenticate(_ *mochi.Client, _ packets.Packet) bool { return true }
func (a *allowAllHook) OnACLCheck(_ *mochi.Client, _ string, _ bool) bool            { return true }

// startRemoteBroker starts an in-memory mochi MQTT broker on a random TCP
// port and returns its address. The broker is stopped when the test ends.
func startRemoteBroker(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() //nolint:errcheck

	remote := mochi.New(&mochi.Options{InlineClient: true})
	_ = remote.AddHook(&allowAllHook{}, nil)
	tcp := listeners.NewTCP(listeners.Config{ID: "t1", Address: addr})
	if err := remote.AddListener(tcp); err != nil {
		t.Fatal(err)
	}
	go remote.Serve()                    //nolint:errcheck
	t.Cleanup(func() { remote.Close() }) //nolint:errcheck
	time.Sleep(50 * time.Millisecond)
	return addr
}

func TestBridge(t *testing.T) {
	addr := startRemoteBroker(t)

	cfg := config.Config{
		Endpoint: "mqtt://" + addr,
		Email:    "test@example.com",
		DeviceState: config.DeviceState{
			Serial: "s", Model: "m", Brand: "b",
			Macaroon: "test-macaroon",
		},
	}

	h := initHookForBridge(t, cfg)
	h.OnStarted()
	if h.mqttClient == nil {
		t.Fatal("expected non-nil mqttClient after OnStarted")
	}

	h.snapPublishers["c1"] = snapPublisherEntry{publisher: "mypub"}
	cl := &mochi.Client{ID: "c1"}

	t.Run("OnSubscribe with remote broker", func(t *testing.T) {
		pk := packets.Packet{Filters: packets.Subscriptions{{Filter: "sensor/#"}}}
		result := h.OnSubscribe(cl, pk)
		if result.Filters[0].Filter == ErrorTopic || result.Filters[0].Filter == DeniedTopic {
			t.Fatalf("got %q", result.Filters[0].Filter)
		}
	})

	t.Run("local response topic is rewritten to global namespace", func(t *testing.T) {
		pk := packets.Packet{
			TopicName:  "request/echo",
			Properties: packets.Properties{ResponseTopic: "response/echo"},
		}
		got, err := h.OnPublish(cl, pk)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Properties.ResponseTopic == "response/echo" {
			t.Fatal("ResponseTopic was not rewritten from local to global namespace")
		}
		if got.Properties.ResponseTopic == "" {
			t.Fatal("ResponseTopic was unexpectedly cleared")
		}
	})

	t.Run("empty response topic is left unchanged", func(t *testing.T) {
		pk := packets.Packet{TopicName: "sensor/temp", Payload: []byte("42")}
		got, err := h.OnPublish(cl, pk)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Properties.ResponseTopic != "" {
			t.Fatalf("ResponseTopic = %q, want empty", got.Properties.ResponseTopic)
		}
	})

	t.Run("OnPublish with remote broker", func(t *testing.T) {
		pk := packets.Packet{TopicName: "sensor/temp", Payload: []byte("42")}
		_, err := h.OnPublish(cl, pk)
		if err != nil {
			t.Fatalf("got %v, want nil", err)
		}
	})

	t.Run("OnStopped disconnects remote", func(t *testing.T) {
		h.OnStopped()
		select {
		case <-h.ctx.Done():
		default:
			t.Fatal("expected context cancelled")
		}
	})

	t.Run("OnPublish after disconnect", func(t *testing.T) {
		// After OnStopped, context is cancelled and connection torn down.
		pk := packets.Packet{TopicName: "sensor/temp", Payload: []byte("42")}
		_, err := h.OnPublish(cl, pk)
		if err != packets.ErrRejectPacket {
			t.Fatalf("got %v, want ErrRejectPacket", err)
		}
	})
}

func TestOnStarted_connectionError(t *testing.T) {
	cfg := config.Config{
		Endpoint: "mqtt://127.0.0.1:1",
		DeviceState: config.DeviceState{
			Serial: "s", Model: "m", Brand: "b",
			Macaroon: "test-macaroon",
		},
	}

	h := initHookForBridge(t, cfg)
	// Cancel context before OnStarted so AwaitConnection fails quickly.
	h.cancel()
	h.OnStarted()
}

func TestOnStarted_newConnectionError(t *testing.T) {
	h := newTestHook(t, defaultCfg())
	// mqttConfig.ServerUrls is nil → autopaho.NewConnection returns error.
	h.OnStarted()
	if h.mqttClient != nil {
		t.Fatal("expected nil mqttClient")
	}
}

// --- newHTTPRequestPublish ---

func TestNewHTTPRequestPublish(t *testing.T) {
	const (
		topic         = "/acct/dev/pub/landscape"
		responseTopic = "/acct/dev/pub/_http-response/corr-123"
		correlation   = "corr-123"
	)
	payload := []byte(`{"method":"POST"}`)

	pub := newHTTPRequestPublish(topic, responseTopic, correlation, payload)

	// QoS 0 is the whole point: a synchronous HTTP RPC must never be persisted
	// in the autopaho session store, or a dropped link wedges the connection in
	// a retransmit loop.
	if pub.QoS != 0 {
		t.Fatalf("QoS = %d, want 0", pub.QoS)
	}
	if pub.QoS != httpRequestQoS {
		t.Fatalf("QoS = %d, want httpRequestQoS (%d)", pub.QoS, httpRequestQoS)
	}
	if pub.Topic != topic {
		t.Fatalf("Topic = %q, want %q", pub.Topic, topic)
	}
	if string(pub.Payload) != string(payload) {
		t.Fatalf("Payload = %q, want %q", pub.Payload, payload)
	}
	if pub.Properties == nil {
		t.Fatal("Properties is nil")
	}
	if pub.Properties.ResponseTopic != responseTopic {
		t.Fatalf("ResponseTopic = %q, want %q", pub.Properties.ResponseTopic, responseTopic)
	}
	if string(pub.Properties.CorrelationData) != correlation {
		t.Fatalf("CorrelationData = %q, want %q", pub.Properties.CorrelationData, correlation)
	}
	if pub.Properties.ContentType != "application/json" {
		t.Fatalf("ContentType = %q, want application/json", pub.Properties.ContentType)
	}
}

// TestNewHTTPRequestPublish_QoSIndependentOfConfig guards against a regression
// where the HTTP request path picks up the configured (durable) QoS. The HTTP
// RPC QoS must stay 0 regardless of the telemetry pub/sub QoS.
func TestNewHTTPRequestPublish_QoSIndependentOfConfig(t *testing.T) {
	h := newTestHook(t, config.Config{AccountID: "acct", QoS: 1})

	pub := newHTTPRequestPublish("/t", "/r", "c", nil)

	if pub.QoS != 0 {
		t.Fatalf("HTTP request QoS = %d, want 0 even when cfg.QoS=%d", pub.QoS, h.cfg.QoS)
	}
}
