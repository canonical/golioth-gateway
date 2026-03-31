// Package hooks implements mochi-mqtt server hooks for telemagent.
//
// It provides snap authentication, topic namespacing, and MQTT message
// bridging between local snaps and a remote broker. Local snaps connect
// to a local MQTT server; messages are rewritten into a global topic
// namespace and forwarded to a remote Canonical Telemetry broker.
package hooks

import (
	"bytes"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/canonical/mqtt.golang/autopaho"
	"github.com/canonical/mqtt.golang/paho"
	mochi "github.com/mochi-mqtt/server/v2"

	"github.com/canonical/telemagent/internal/config"
	"github.com/canonical/telemagent/internal/macaroon"
	"github.com/canonical/telemagent/internal/snapdclient"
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

// Hook implements the mochi-mqtt hook interface for telemagent.
type Hook struct {
	mochi.HookBase

	server *mochi.Server
	cfg    config.Config

	// deviceID is the composite device identifier (serial.model.brand-id)
	// resolved once at init from the snapd serial assertion.
	deviceID string

	// Remote broker connection state.
	mqttConfig autopaho.ClientConfig
	mqttClient *autopaho.ConnectionManager
	router     paho.Router

	// snapClients caches snap identity keyed by mochi client ID.
	// Populated during OnConnectAuthenticate, read by other hooks.
	snapClientsMu sync.RWMutex
	snapClients   map[string]snapInfo

	// publisherCache caches publisher identity lookups with TTL.
	publisherCacheMu sync.RWMutex
	publisherCache   map[string]publisherCacheEntry
}

// snapInfo holds cached identity information for a connected snap client.
type snapInfo struct {
	publisher string
	name      string
}

// publisherCacheEntry holds a cached result from a publisher identity lookup.
type publisherCacheEntry struct {
	known   bool
	checked time.Time
}

// ID returns the hook identifier.
func (h *Hook) ID() string {
	return "telemagent"
}

// Provides indicates which mochi-mqtt hook events this hook handles.
func (h *Hook) Provides(b byte) bool {
	return bytes.Contains([]byte{
		mochi.OnConnectAuthenticate,
		mochi.OnDisconnect,
		mochi.OnSubscribe,
		mochi.OnACLCheck,
		mochi.OnPublish,
		mochi.OnPacketEncode,
		mochi.OnStarted,
	}, []byte{b})
}

// Init initializes the hook by reading the device session macaroon and
// configuring the connection to the remote MQTT broker.
func (h *Hook) Init(cfg any) error {
	opts, ok := cfg.(*HookOptions)
	if !ok || opts == nil || opts.Server == nil {
		return mochi.ErrInvalidConfigType
	}

	h.server = opts.Server
	h.cfg = opts.Cfg
	h.snapClients = make(map[string]snapInfo)
	h.publisherCache = make(map[string]publisherCacheEntry)

	deviceID, err := snapdclient.GetDeviceID()
	if err != nil {
		return fmt.Errorf("could not determine device ID: %w", err)
	}
	h.deviceID = deviceID

	deviceMacaroon, err := macaroon.ReadDeviceSessionMacaroon("")
	if err != nil {
		return fmt.Errorf("could not read device macaroon: %w", err)
	}

	h.Log.Info("hook initialized",
		"device_id", h.deviceID,
		"macaroon_prefix", deviceMacaroon[:min(8, len(deviceMacaroon))])

	brokerURL, err := url.Parse(h.cfg.Endpoint)
	if err != nil {
		return fmt.Errorf("could not parse broker endpoint: %w", err)
	}

	h.router = paho.NewStandardRouter()
	h.mqttConfig = h.newRemoteClientConfig(brokerURL, deviceMacaroon)

	return nil
}
