package hooks

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
)

const publishTimeout = 10 * time.Second

// ErrSubscriptionDenied indicates the remote broker rejected a subscription
// with a SUBACK failure reason code (>= 0x80), as opposed to a transient
// connection error. It lets OnSubscribe surface the denial back to the local
// snap instead of returning a false success.
var ErrSubscriptionDenied = errors.New("remote broker denied subscription")

// OnStarted is called when the local MQTT server starts. It establishes
// the connection to the remote MQTT broker.
func (h *Hook) OnStarted() {
	c, err := autopaho.NewConnection(h.ctx, h.mqttConfig)
	if err != nil {
		h.Log.Error("failed to connect to remote broker", "error", err)
		return
	}
	h.mqttClient = c

	if err := h.mqttClient.AwaitConnection(h.ctx); err != nil {
		h.Log.Error("timed out waiting for remote broker connection", "error", err)
	}
}

// newRemoteClientConfig builds the autopaho client configuration used to
// connect to the remote MQTT broker.
func (h *Hook) newRemoteClientConfig(brokerURL *url.URL, deviceMacaroon string) autopaho.ClientConfig {
	return autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{brokerURL},
		KeepAlive:                     20,
		CleanStartOnInitialConnection: false,
		SessionExpiryInterval:         60,
		TlsCfg:                        h.cfg.BrokerTLSConfig,
		OnConnectionUp: func(_ *autopaho.ConnectionManager, _ *paho.Connack) {
			h.Log.Info("connected to remote MQTT broker",
				"endpoint", h.cfg.Endpoint,
				"device_id", h.deviceID,
				"email", h.cfg.Email)
		},
		OnConnectError: func(err error) {
			h.Log.Error("failed to connect to remote broker", "error", err)
		},
		ConnectUsername: h.deviceID,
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
			ClientID: h.deviceID + "-" + strconv.Itoa(1e4+rand.Int()%9e4),
			OnClientError: func(err error) {
				h.Log.Error("client error", "error", err)
			},
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){
				func(pr paho.PublishReceived) (bool, error) {
					if err := h.injectPublish(pr.Packet); err != nil {
						return false, err
					}
					h.Log.Debug("forwarded remote message to local subscribers", "global", pr.Packet.Topic)
					return true, nil
				},
			},
			OnServerDisconnect: func(d *paho.Disconnect) {
				h.Log.Info("server requested disconnect", "reason_code", d.ReasonCode)
			},
		},
	}
}

// OnSubscribe rewrites local topic names into the global namespace and
// subscribes to them on the remote broker. Topics already in the global
// namespace (starting with '/') are validated against the snap publisher.
func (h *Hook) OnSubscribe(cl *mochi.Client, pk packets.Packet) packets.Packet {
	publisher, err := h.snapPublisher(cl.ID)
	if err != nil {
		h.Log.Warn("cannot get snap publisher", "error", err)
		return packets.Packet{Filters: packets.Subscriptions{{Filter: ErrorTopic}}}
	}

	for i := range pk.Filters {
		filter := &pk.Filters[i]

		filter.Filter = h.resolveSubscribeTopic(filter.Filter, publisher)
		if filter.Filter == DeniedTopic || filter.Filter == ErrorTopic {
			continue
		}

		if err := h.subscribeRemote(filter.Filter); err != nil {
			// A definitive broker authorization denial (e.g. a cross-account
			// topic the device has no rule for) must be surfaced to the snap
			// as a SUBACK failure; otherwise it sees a false success and
			// silently receives nothing. Rewriting to DeniedTopic makes the
			// subsequent OnACLCheck reject it, yielding a SUBACK failure code.
			if errors.Is(err, ErrSubscriptionDenied) {
				h.Log.Warn("remote broker denied subscription",
					"topic", filter.Filter, "error", err)
				filter.Filter = DeniedTopic
				continue
			}
			// Transient failures (connection lost, timeout) are not
			// authorization decisions; paho's session re-establishes the
			// subscription on reconnect, so leave the SUBACK as a success.
			h.Log.Error("failed to subscribe on remote broker",
				"topic", filter.Filter, "error", err)
		}
	}

	return pk
}

// OnPublish handles message publishing from local snaps to the remote broker.
// Local topics are rewritten into the global namespace before forwarding.
// If the packet carries an MQTT5 ResponseTopic property, it is rewritten
// into the global namespace using the same rules as the publish topic.
func (h *Hook) OnPublish(cl *mochi.Client, pk packets.Packet) (packets.Packet, error) {
	if cl.Net.Inline {
		return pk, nil
	}

	publisher, err := h.snapPublisher(cl.ID)
	if err != nil {
		h.Log.Warn("cannot get snap publisher", "error", err)
		return packets.Packet{}, errors.New("cannot get snap publisher")
	}

	pk.TopicName, err = h.resolvePublishTopic(pk.TopicName, publisher)
	if err != nil {
		return packets.Packet{}, packets.ErrRejectPacket
	}

	pk.Properties.ResponseTopic, err = h.resolveOptionalTopic(pk.Properties.ResponseTopic, publisher)
	if err != nil {
		return packets.Packet{}, fmt.Errorf("response topic: %w", err)
	}

	if err := h.publishRemote(pk); err != nil {
		// Log the error ourselves with just the relevant fields, then
		// return ErrRejectPacket so mochi does not emit its own noisy
		// packet dump at ERROR level.
		h.Log.Error("failed to publish to remote broker",
			"topic", pk.TopicName, "error", err)
		return packets.Packet{}, packets.ErrRejectPacket
	}

	// Return the (rewritten) packet with no error so mochi sends a PUBACK
	// to the publishing snap. There are no local subscribers; mochi's
	// publishToSubscribers is a no-op.
	return pk, nil
}

// OnPacketEncode strips the global namespace prefix from messages delivered to
// local subscribers so that they see only their local topic names.
func (h *Hook) OnPacketEncode(cl *mochi.Client, pk packets.Packet) packets.Packet {
	if pk.FixedHeader.Type != packets.Publish {
		return pk
	}

	// Global topics have the form: /<email>/<deviceID>/<publisher>/<local...>
	levels := strings.Split(pk.TopicName, "/")
	levels = levels[1:] // drop leading empty element from leading '/'

	if len(levels) <= 2 {
		h.Log.Warn("topic too short for global namespace stripping", "topic", pk.TopicName)
		return pk
	}

	publisher, err := h.snapPublisher(cl.ID)
	if err != nil {
		h.Log.Warn("cannot get snap publisher", "error", err)
		return pk
	}

	// Only strip when the message is addressed to this device/publisher.
	if h.deviceID != levels[1] || publisher != levels[2] {
		return pk
	}

	pk.TopicName = strings.Join(levels[3:], "/")
	return pk
}

// resolveSubscribeTopic converts a local topic to the global namespace or
// validates an already-global topic. Returns DeniedTopic on policy violations.
func (h *Hook) resolveSubscribeTopic(topic, snapPublisher string) string {
	if topic == "" {
		return ErrorTopic
	}

	switch {
	case topic[0] == '/' && !h.isAllowedSubscription(topic, snapPublisher):
		return DeniedTopic
	case topic[0] == '/':
		return topic
	case topic[0] == '$':
		h.Log.Error("local namespace topics cannot start with $", "topic", topic)
		return DeniedTopic
	}

	globalTopic := fmt.Sprintf("/%s/+/%s/%s", h.accountNamespace(), snapPublisher, topic)
	h.Log.Debug("converted subscribe topic to global namespace", "local", topic, "global", globalTopic)
	return globalTopic
}

// resolveOptionalTopic rewrites topic into the global namespace using
// resolvePublishTopic. If topic is empty it is returned unchanged.
func (h *Hook) resolveOptionalTopic(topic, publisher string) (string, error) {
	if topic == "" {
		return "", nil
	}
	return h.resolvePublishTopic(topic, publisher)
}

// resolvePublishTopic converts a local topic to the global namespace or
// validates an already-global topic for publishing.
func (h *Hook) resolvePublishTopic(topic, snapPublisher string) (string, error) {
	if topic == "" {
		return "", errors.New("empty topic")
	}

	switch {
	case topic[0] == '/' && !isAllowedPublishTopic(topic, snapPublisher):
		h.Log.Warn("topic not allowed for publishing", "topic", topic)
		return "", fmt.Errorf("topic %q not allowed for publisher %s", topic, snapPublisher)
	case topic[0] == '/':
		return topic, nil
	case topic[0] == '$':
		h.Log.Error("local namespace topic cannot start with $", "topic", topic)
		return "", errors.New("local namespace topic cannot start with $")
	}

	globalTopic := fmt.Sprintf("/%s/%s/%s/%s", h.accountNamespace(), h.deviceID, snapPublisher, topic)
	h.Log.Debug("converted publish topic to global namespace",
		"local", topic, "global", globalTopic, "publisher", snapPublisher)
	return globalTopic, nil
}

// OnStopped is called when the local MQTT server stops. It cancels the
// root context, which tears down the remote broker connection and unblocks
// any in-flight operations.
func (h *Hook) OnStopped() {
	h.cancel()
	if h.mqttClient != nil {
		_ = h.mqttClient.Disconnect(context.Background())
	}
	h.Log.Info("remote broker connection closed")
}

// subscribeRemote subscribes to a topic on the remote broker using the
// configured QoS level. NoLocal prevents the broker from echoing our own
// publishes back to the bridge, avoiding double local delivery.
func (h *Hook) subscribeRemote(topic string) error {
	suback, err := h.mqttClient.Subscribe(h.ctx, &paho.Subscribe{
		Subscriptions: []paho.SubscribeOptions{
			{Topic: topic, QoS: h.cfg.QoS, NoLocal: true},
		},
	})
	if err != nil {
		// A SUBACK reason code >= 0x80 is a failure: the broker definitively
		// rejected this subscription. Lower codes are granted-QoS successes,
		// so only wrap a genuine failure as ErrSubscriptionDenied; anything
		// else (nil Suback, or a success code paired with an error) is treated
		// as a transient error.
		if suback != nil && len(suback.Reasons) > 0 && suback.Reasons[0] >= 0x80 {
			return fmt.Errorf("%w: reason code 0x%02x", ErrSubscriptionDenied, suback.Reasons[0])
		}
		return err
	}
	return nil
}

// publishRemote forwards a packet to the remote broker using the configured
// QoS level. A timeout prevents indefinite blocking when the remote broker is
// unreachable. MQTT 5.0 properties (ResponseTopic, CorrelationData, etc.) are
// forwarded so that request/response flows work end-to-end.
func (h *Hook) publishRemote(pk packets.Packet) error {
	ctx, cancel := context.WithTimeout(h.ctx, publishTimeout)
	defer cancel()

	pub := &paho.Publish{
		QoS:     h.cfg.QoS,
		Topic:   pk.TopicName,
		Payload: pk.Payload,
		Retain:  pk.FixedHeader.Retain,
	}
	pub.Properties = mochiPropsToPaho(pk.Properties)

	_, err := h.mqttClient.Publish(ctx, pub)
	return err
}

// injectPublish forwards a paho Publish into the local mochi broker,
// preserving MQTT 5.0 properties.
func (h *Hook) injectPublish(pub *paho.Publish) error {
	cl, ok := h.server.Clients.Get(mochi.InlineClientId)
	if !ok {
		return errors.New("inline client not available")
	}

	pk := packets.Packet{
		FixedHeader: packets.FixedHeader{
			Type:   packets.Publish,
			Qos:    pub.QoS,
			Retain: pub.Retain,
		},
		TopicName:  pub.Topic,
		Payload:    pub.Payload,
		PacketID:   uint16(pub.QoS),
		Properties: pahoPropToMochi(pub.Properties),
	}

	return h.server.InjectPacket(cl, pk)
}

// mochiPropsToPaho converts mochi packet properties to paho publish
// properties.
func mochiPropsToPaho(mp packets.Properties) *paho.PublishProperties {
	pp := &paho.PublishProperties{
		ResponseTopic:   mp.ResponseTopic,
		CorrelationData: mp.CorrelationData,
		ContentType:     mp.ContentType,
	}
	if mp.PayloadFormatFlag {
		pp.PayloadFormat = new(mp.PayloadFormat)
	}
	if mp.MessageExpiryInterval > 0 {
		pp.MessageExpiry = new(mp.MessageExpiryInterval)
	}
	for _, u := range mp.User {
		pp.User = append(pp.User, paho.UserProperty{Key: u.Key, Value: u.Val})
	}
	return pp
}

// pahoPropToMochi converts paho publish properties to mochi packet
// properties.
func pahoPropToMochi(pp *paho.PublishProperties) packets.Properties {
	if pp == nil {
		return packets.Properties{}
	}
	mp := packets.Properties{
		ResponseTopic:   pp.ResponseTopic,
		CorrelationData: pp.CorrelationData,
		ContentType:     pp.ContentType,
	}
	if pp.PayloadFormat != nil {
		mp.PayloadFormat = *pp.PayloadFormat
		mp.PayloadFormatFlag = true
	}
	if pp.MessageExpiry != nil {
		mp.MessageExpiryInterval = *pp.MessageExpiry
	}
	for _, u := range pp.User {
		mp.User = append(mp.User, packets.UserProperty{Key: u.Key, Val: u.Value})
	}
	return mp
}

// accountNamespace returns the top-level MQTT topic namespace segment for this
// device. It uses the TMS account ID when available, falling back to the
// configured email for environments where device registration is disabled.
func (h *Hook) accountNamespace() string {
	if h.cfg.AccountID != "" {
		return h.cfg.AccountID
	}
	return h.cfg.Email
}

// isAllowedPublishTopic checks whether snapPublisher owns the given global topic.
// Global topics have the structure: /<accountNamespace>/<deviceID>/<publisher>/<local...>
func isAllowedPublishTopic(topic, snapPublisher string) bool {
	levels := strings.Split(topic, "/")[1:]
	if len(levels) <= 2 {
		return false
	}

	return levels[2] == snapPublisher
}
