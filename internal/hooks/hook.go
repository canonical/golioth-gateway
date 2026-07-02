// Package hooks implements mochi-mqtt server hooks for connect-agent.
//
// It provides snap authentication, topic namespacing, and MQTT message
// bridging between local snaps and a remote broker. Local snaps connect
// to a local MQTT server; messages are rewritten into a global topic
// namespace and forwarded to a remote Canonical Telemetry broker.
package hooks

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	mochi "github.com/mochi-mqtt/server/v2"

	"github.com/canonical/connect-agent/internal/config"
	"github.com/canonical/connect-agent/internal/mqttrpc"
	"github.com/canonical/connect-agent/internal/peercred"
	"github.com/canonical/connect-agent/internal/snapdclient"
)

const (
	// DeniedTopic replaces a topic that failed an access-control check.
	DeniedTopic = "DENIED"
	// ErrorTopic replaces a topic when an internal error occurs.
	ErrorTopic = "ERROR"
)

// HookOptions contains configuration passed to the hook during initialization.
type HookOptions struct {
	Server *mochi.Server
	Cfg    config.Config
}

// Hook implements the mochi-mqtt hook interface for connect-agent.
type Hook struct {
	mochi.HookBase

	server *mochi.Server
	cfg    config.Config
	snapd  *snapdclient.Client

	// ctx is the root context for the hook's lifecycle. It is cancelled
	// when the server stops, which tears down the remote broker connection
	// and unblocks any in-flight publish/subscribe calls.
	ctx    context.Context
	cancel context.CancelFunc

	// deviceID is the composite device identifier (serial.model.brand-id)
	// resolved once at init from the snapd serial assertion.
	deviceID string

	// Remote broker connection state.
	mqttConfig autopaho.ClientConfig
	mqttClient *autopaho.ConnectionManager

	// rpc tracks in-flight HTTP-over-MQTT request/response calls keyed by
	// correlation data. Populated by Request, drained in OnPublishReceived.
	rpc *mqttrpc.Client

	// snapPublishers caches the publisher string keyed by mochi client ID.
	// Populated during OnConnectAuthenticate, read by other hooks.
	// The client pointer guards against a stale OnDisconnect evicting a
	// newer reconnection's entry (see OnDisconnect).
	snapPublishersMu sync.RWMutex
	snapPublishers   map[string]snapPublisherEntry

	// publisherCache caches publisher identity lookups with TTL.
	publisherCacheMu sync.RWMutex
	publisherCache   map[string]publisherCacheEntry

	// desiredSubs is the set of remote topic filters that must be active on
	// the remote broker. It is the source of truth replayed by
	// resubscribeAll on every connection-up, so subscriptions survive a
	// session expiry where the broker discarded our prior state.
	subsMu      sync.Mutex
	desiredSubs map[string]struct{}

	// ownerFn resolves a PID to a caller identity (snap or allow-listed
	// system service). Defaults to peercred.Owner; overridden in tests to
	// bypass /proc lookup.
	ownerFn func(pid int32) (peercred.Identity, error)
}

// snapPublisherEntry pairs a publisher string with the mochi client that set it.
type snapPublisherEntry struct {
	publisher string
	client    *mochi.Client
}

// publisherCacheEntry holds a cached result from a publisher identity lookup.
type publisherCacheEntry struct {
	known   bool
	checked time.Time
}

// New returns a Hook ready to be registered with a mochi server.
func New() *Hook {
	return &Hook{rpc: mqttrpc.New()}
}

// ID returns the hook identifier.
func (h *Hook) ID() string {
	return "connect-agent"
}

// Provides indicates which mochi-mqtt hook events this hook handles.
func (h *Hook) Provides(b byte) bool {
	switch b {
	case mochi.OnConnectAuthenticate,
		mochi.OnDisconnect,
		mochi.OnSubscribe,
		mochi.OnACLCheck,
		mochi.OnPublish,
		mochi.OnPacketEncode,
		mochi.OnStarted,
		mochi.OnStopped:
		return true
	}
	return false
}

// Init initializes the hook by reading the device session macaroon and
// configuring the connection to the remote MQTT broker.
func (h *Hook) Init(cfg any) error {
	opts, ok := cfg.(*HookOptions)
	if !ok || opts == nil || opts.Server == nil {
		return mochi.ErrInvalidConfigType
	}

	h.ctx, h.cancel = context.WithCancel(context.Background())
	h.server = opts.Server
	h.cfg = opts.Cfg
	h.snapd = snapdclient.Default()
	h.snapPublishers = make(map[string]snapPublisherEntry)
	h.publisherCache = make(map[string]publisherCacheEntry)
	h.desiredSubs = make(map[string]struct{})
	h.ownerFn = peercred.Owner
	if h.rpc == nil {
		h.rpc = mqttrpc.New()
	}

	device := opts.Cfg.DeviceState
	h.deviceID = device.ID()

	// Seed the durable subscription set with the HTTP-over-MQTT response
	// subtree so connector responses are always delivered. resubscribeAll
	// (re-)establishes it on every connection-up, including after a session
	// expiry where the broker discarded our prior subscriptions.
	if h.cfg.HTTPEnabled {
		h.desiredSubs[h.httpResponseSubscription()] = struct{}{}
	}

	h.Log.Info("hook initialized",
		"device_id", h.deviceID,
		"macaroon_prefix", device.Macaroon[:min(8, len(device.Macaroon))])

	brokerURL, err := url.Parse(h.cfg.Endpoint)
	if err != nil {
		return fmt.Errorf("could not parse broker endpoint: %w", err)
	}

	h.mqttConfig = h.newRemoteClientConfig(brokerURL, device.Macaroon)

	return nil
}
