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
	"math/rand"
	"net/url"
	"strconv"
	"sync"

	"github.com/canonical/mqtt.golang/autopaho"
	"github.com/canonical/mqtt.golang/paho"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/canonical/telemagent/internal/config"
	"github.com/canonical/telemagent/internal/macaroon"
	"github.com/canonical/telemagent/internal/utils"
)

const (
	// DeniedTopic replaces a topic that failed an access-control check.
	DeniedTopic = "DENIED"
	// ErrorTopic replaces a topic when an internal error occurs.
	ErrorTopic = "ERROR"
)

// HookOptions contains configuration for the telemagent hook.
type HookOptions struct {
	Server     *mochi.Server
	mqttConfig autopaho.ClientConfig
	mqttClient *autopaho.ConnectionManager
	router     paho.Router
	Cfg        config.Config
}

// snapInfo holds cached identity information for a connected snap client.
type snapInfo struct {
	publisher string
	name      string
}

// Hook implements the mochi-mqtt hook interface for telemagent.
type Hook struct {
	mochi.HookBase
	config *HookOptions

	// snapClients caches snap identity keyed by mochi client ID.
	// Populated during OnConnectAuthenticate, read by other hooks.
	snapClientsMu sync.RWMutex
	snapClients   map[string]snapInfo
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

// Init initializes the hook by reading the device session macaroon from
// snapd's state.json and configuring the connection to the remote MQTT broker.
func (h *Hook) Init(cfg any) error {
	h.Log.Info("initialised")

	opts, ok := cfg.(*HookOptions)
	if !ok || opts == nil || opts.Server == nil {
		return mochi.ErrInvalidConfigType
	}
	h.config = opts
	h.snapClients = make(map[string]snapInfo)

	deviceMacaroon, err := macaroon.ReadDeviceSessionMacaroon("")
	if err != nil {
		h.Log.Error("failed to read device session macaroon", "error", err)
		return fmt.Errorf("reading device macaroon: %w", err)
	}

	deviceID, err := utils.GetDeviceID()
	if err != nil {
		h.Log.Warn("could not determine device ID", "error", err)
	}

	h.Log.Info("acquired device session macaroon",
		"prefix", deviceMacaroon[:min(8, len(deviceMacaroon))],
		"suffix", deviceMacaroon[max(0, len(deviceMacaroon)-8):])

	brokerURL, err := url.Parse(h.config.Cfg.Endpoint)
	if err != nil {
		return fmt.Errorf("parsing broker endpoint: %w", err)
	}

	h.config.router = paho.NewStandardRouter()
	h.config.mqttConfig = h.newRemoteClientConfig(brokerURL, deviceID, deviceMacaroon)

	return nil
}

// newRemoteClientConfig builds the autopaho client configuration used to
// connect to the remote MQTT broker.
func (h *Hook) newRemoteClientConfig(brokerURL *url.URL, deviceID, deviceMacaroon string) autopaho.ClientConfig {
	return autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{brokerURL},
		KeepAlive:                     20,
		CleanStartOnInitialConnection: false,
		SessionExpiryInterval:         60,
		TlsCfg:                        h.config.Cfg.TLSConfig,
		OnConnectionUp: func(_ *autopaho.ConnectionManager, _ *paho.Connack) {
			h.Log.Info("connected to remote MQTT broker",
				"endpoint", h.config.Cfg.Endpoint,
				"device_id", deviceID,
				"email", h.config.Cfg.Email,
				"macaroon_prefix", deviceMacaroon[:min(8, len(deviceMacaroon))],
				"macaroon_suffix", deviceMacaroon[max(0, len(deviceMacaroon)-8):])
		},
		OnConnectError: func(err error) {
			h.Log.Error("error whilst attempting connection", "error", err)
		},
		ConnectUsername: deviceID,
		ConnectPassword: []byte(deviceMacaroon),
		ConnectPacketBuilder: func(cp *paho.Connect, _ *url.URL) (*paho.Connect, error) {
			if cp.Properties == nil {
				cp.Properties = &paho.ConnectProperties{}
			}
			cp.Properties.User = append(cp.Properties.User,
				paho.UserProperty{Key: "client-type", Value: "device"})
			return cp, nil
		},
		ClientConfig: paho.ClientConfig{
			ClientID: deviceID + "-" + strconv.Itoa(1e4+rand.Int()%9e4),
			OnClientError: func(err error) {
				h.Log.Error("client error", "error", err)
			},
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){
				func(p paho.PublishReceived) (bool, error) {
					h.config.router.Route(p.Packet.Packet())
					return false, nil
				},
			},
			OnServerDisconnect: func(d *paho.Disconnect) {
				h.Log.Info("server requested disconnect", "reason_code", d.ReasonCode)
			},
		},
	}
}

// OnConnectAuthenticate verifies that the connecting client is a snap by
// inspecting the process that owns the TCP connection. The snap identity is
// cached so that subsequent hooks (publish, subscribe) don't need to re-scan
// /proc, which avoids race conditions with short-lived clients.
func (h *Hook) OnConnectAuthenticate(cl *mochi.Client, pk packets.Packet) bool {
	snapPublisher, snapName, err := utils.GetSnapInfoFromConn(cl.Net.Conn.RemoteAddr().String())
	if err != nil {
		h.Log.Error("failed to get snap info", "error", err)
		return false
	}

	h.snapClientsMu.Lock()
	h.snapClients[cl.ID] = snapInfo{publisher: snapPublisher, name: snapName}
	h.snapClientsMu.Unlock()

	h.Log.Info("authenticated snap connection", "snap", snapName, "publisher", snapPublisher)
	return true
}

// getSnapInfo returns the cached snap identity for a client, or an error
// if the client was not previously authenticated.
func (h *Hook) getSnapInfo(clientID string) (snapInfo, error) {
	h.snapClientsMu.RLock()
	info, ok := h.snapClients[clientID]
	h.snapClientsMu.RUnlock()
	if !ok {
		return snapInfo{}, fmt.Errorf("no cached snap info for client %s", clientID)
	}
	return info, nil
}

// OnDisconnect cleans up cached snap info when a client disconnects.
func (h *Hook) OnDisconnect(cl *mochi.Client, err error, expire bool) {
	h.snapClientsMu.Lock()
	delete(h.snapClients, cl.ID)
	h.snapClientsMu.Unlock()
}
