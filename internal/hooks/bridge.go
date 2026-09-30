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

	"github.com/canonical/connect-agent/internal/mqttrpc"
)

const publishTimeout = 10 * time.Second

// ErrSubscriptionDenied indicates the remote broker rejected a subscription
// with a SUBACK failure reason code (>= 0x80), as opposed to a transient
// connection error. It lets OnSubscribe surface the denial back to the local
// snap instead of returning a false success.
var ErrSubscriptionDenied = errors.New("remote broker denied subscription")

// sessionExpiryInterval is how long (in seconds) the remote broker retains this
// device's MQTT session after the link drops. It must comfortably exceed the
// worst-case control-plane (TMS) outage so a transient auth blip does not
// expire the session and force a SessionPresent=0 reconnect. As defence in
// depth, resubscribeAll re-establishes every subscription on connection-up, so
// even a lost session no longer silently drops subscriptions.
const sessionExpiryInterval = 3600

// httpResponsePrefix is the reserved topic segment under which the HTTP_PROXY
// connector publishes responses. Messages in this subtree are routed to the
// RPC registry instead of being injected to local subscribers.
const httpResponsePrefix = "_http-response"

// httpRequestQoS is the QoS used for synchronous HTTP-over-MQTT requests.
//
// It is deliberately 0 (at-most-once), unlike the telemetry pub/sub path which
// uses the configured QoS (default 1). An HTTP request is a short-lived RPC
// bounded by HTTP_REQUEST_TIMEOUT: if delivery fails the caller simply gets an
// error and retries with a fresh request. Publishing it at QoS 1 would persist
// it in the autopaho session store; if the link drops before the PUBACK, every
// subsequent reconnect retransmits that now-stale request first, which can wedge
// the connection in a retransmit loop ("failed to retransmit message ...").
// QoS 0 messages are never stored, so a dropped link can never wedge the bridge.
const httpRequestQoS = 0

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
		return
	}
}

// newRemoteClientConfig builds the autopaho client configuration used to
// connect to the remote MQTT broker.
func (h *Hook) newRemoteClientConfig(brokerURL *url.URL, deviceMacaroon string) autopaho.ClientConfig {
	return autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{brokerURL},
		KeepAlive:                     20,
		CleanStartOnInitialConnection: false,
		SessionExpiryInterval:         sessionExpiryInterval,
		TlsCfg:                        h.cfg.BrokerTLSConfig,
		OnConnectionUp: func(cm *autopaho.ConnectionManager, _ *paho.Connack) {
			h.Log.Info("connected to remote MQTT broker",
				"endpoint", h.cfg.Endpoint,
				"device_id", h.deviceID,
				"email", h.cfg.Email)
			h.resubscribeAll(cm)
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
			ClientID: h.deviceID + "-" + strconv.Itoa(1e4+rand.Int()%9e4), // #nosec G404
			OnClientError: func(err error) {
				h.Log.Error("client error", "error", err)
			},
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){
				func(pr paho.PublishReceived) (bool, error) {
					if h.deliverHTTPResponse(pr.Packet) {
						return true, nil
					}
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

	// Global topics have the form: /<account>/<deviceID>/<publisher>/<local...>
	t, ok := parseGlobalTopic(pk.TopicName)
	if !ok {
		h.Log.Warn("topic not in the global namespace; not stripping", "topic", pk.TopicName)
		return pk
	}

	publisher, err := h.snapPublisher(cl.ID)
	if err != nil {
		h.Log.Warn("cannot get snap publisher", "error", err)
		return pk
	}

	// Only strip when the message is addressed to this device/publisher.
	if h.deviceID != t.Device || publisher != t.Publisher {
		return pk
	}

	pk.TopicName = strings.Join(t.Local, "/")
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

// subscribeRemote records topic in the durable subscription set and subscribes
// to it on the remote broker. Recording the intent first ensures the topic is
// replayed by resubscribeAll after any reconnect, even if this immediate
// subscribe fails transiently. A definitive denial (ErrSubscriptionDenied) is
// dropped from the durable set so it is not retried on every reconnect; only
// transient failures are replayed.
func (h *Hook) subscribeRemote(topic string) error {
	h.rememberSub(topic)
	err := h.subscribeWith(h.mqttClient, topic)
	if errors.Is(err, ErrSubscriptionDenied) {
		h.forgetSub(topic)
	}
	return err
}

// rememberSub adds topic to the durable subscription set.
func (h *Hook) rememberSub(topic string) {
	h.subsMu.Lock()
	h.desiredSubs[topic] = struct{}{}
	h.subsMu.Unlock()
}

// forgetSub removes topic from the durable subscription set so it is no longer
// replayed by resubscribeAll.
func (h *Hook) forgetSub(topic string) {
	h.subsMu.Lock()
	delete(h.desiredSubs, topic)
	h.subsMu.Unlock()
}

// subscribeWith subscribes to a single topic on cm using the configured QoS
// level. NoLocal prevents the broker from echoing our own publishes back to the
// bridge, avoiding double local delivery. A SUBACK reason code >= 0x80 is a
// definitive denial and is surfaced as ErrSubscriptionDenied so OnSubscribe can
// report it back to the local snap instead of returning a false success; any
// other error is treated as transient.
func (h *Hook) subscribeWith(cm *autopaho.ConnectionManager, topic string) error {
	suback, err := cm.Subscribe(h.ctx, &paho.Subscribe{
		Subscriptions: []paho.SubscribeOptions{
			{Topic: topic, QoS: h.cfg.QoS, NoLocal: true},
		},
	})
	if suback != nil {
		for i, code := range suback.Reasons {
			if code >= 0x80 {
				return fmt.Errorf("%w: subscription[%d] for topic %q reason 0x%02x",
					ErrSubscriptionDenied, i, topic, code)
			}
		}
	}
	if err != nil {
		return err
	}
	return nil
}

// resubscribeAll re-establishes every durable subscription on cm. autopaho
// invokes it from OnConnectionUp, so subscriptions survive a session expiry
// (SessionPresent=0) where the broker has discarded our prior state. It uses
// the connection manager handed to the callback rather than h.mqttClient, which
// may not yet be assigned on the very first connection-up.
func (h *Hook) resubscribeAll(cm *autopaho.ConnectionManager) {
	h.subsMu.Lock()
	topics := make([]string, 0, len(h.desiredSubs))
	for t := range h.desiredSubs {
		topics = append(topics, t)
	}
	h.subsMu.Unlock()

	for _, t := range topics {
		if err := h.subscribeWith(cm, t); err != nil {
			// A definitive denial is dropped so it is not retried on every
			// subsequent reconnect; transient failures stay for replay.
			if errors.Is(err, ErrSubscriptionDenied) {
				h.forgetSub(t)
				h.Log.Warn("remote broker denied subscription; dropping from durable set",
					"topic", t, "error", err)
				continue
			}
			h.Log.Error("could not re-establish subscription on remote broker",
				"topic", t, "error", err)
		}
	}
}

// httpResponseSubscription returns the device-scoped wildcard filter covering
// the HTTP-over-MQTT response subtree for every publisher on this device:
//
//	/<account>/<deviceID>/+/_http-response/#
//
// A single durable subscription replaces per-request subscribe/unsubscribe
// churn: it costs no extra round-trip on the synchronous request path and,
// because resubscribeAll replays it, it cannot be lost to a reconnect.
func (h *Hook) httpResponseSubscription() string {
	return fmt.Sprintf("/%s/%s/+/%s/#", h.accountNamespace(), h.deviceID, httpResponsePrefix)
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

// ErrBridgeNotReady is returned by Request before the remote broker
// connection has been established.
var ErrBridgeNotReady = errors.New("remote broker connection not ready")

// AccountNamespace exposes the top-level topic namespace segment for the HTTP
// bridge. It satisfies the consumer-side Bridge interface in internal/httpserver.
func (h *Hook) AccountNamespace() string { return h.accountNamespace() }

// DeviceID returns the composite device identifier (serial.model.brand).
func (h *Hook) DeviceID() string { return h.deviceID }

// Request publishes payload to the global request topic for (publisher,
// service) over the shared remote broker connection and blocks until the
// correlated response is received or ctx is done. The payload and returned
// bytes are the request/response envelopes defined by the HTTP_PROXY
// connector. This bypasses the mochi ACL pipeline by design: authorization is
// delegated entirely to EMQX/TMS/OpenFGA.
func (h *Hook) Request(ctx context.Context, publisher, service string, payload []byte) ([]byte, error) {
	if h.mqttClient == nil {
		return nil, ErrBridgeNotReady
	}

	correlation := mqttrpc.NewID()
	topic := fmt.Sprintf("/%s/%s/%s/%s", h.accountNamespace(), h.deviceID, publisher, service)
	responseTopic := fmt.Sprintf("/%s/%s/%s/%s/%s",
		h.accountNamespace(), h.deviceID, publisher, httpResponsePrefix, correlation)

	// The response is delivered via the durable httpResponseSubscription
	// wildcard established at startup and replayed on every reconnect; no
	// per-request subscribe is needed here.
	ch := h.rpc.Register(correlation)
	defer h.rpc.Cancel(correlation)

	pub := newHTTPRequestPublish(topic, responseTopic, correlation, payload)

	if _, err := h.mqttClient.Publish(ctx, pub); err != nil {
		return nil, fmt.Errorf("publish HTTP request: %w", err)
	}

	h.Log.Debug("bridged HTTP request to remote broker",
		"topic", topic, "correlation", correlation)

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case resp := <-ch:
		return resp.Payload, nil
	}
}

// newHTTPRequestPublish builds the paho Publish for a synchronous
// HTTP-over-MQTT request. It always uses httpRequestQoS (0) so the request is
// never persisted in the session store; see httpRequestQoS for the rationale.
func newHTTPRequestPublish(topic, responseTopic, correlation string, payload []byte) *paho.Publish {
	return &paho.Publish{
		QoS:     httpRequestQoS,
		Topic:   topic,
		Payload: payload,
		Properties: &paho.PublishProperties{
			ResponseTopic:   responseTopic,
			CorrelationData: []byte(correlation),
			ContentType:     "application/json",
		},
	}
}

// deliverHTTPResponse routes a message in the reserved HTTP response subtree to
// the waiting Request caller, keyed by correlation data. It reports whether the
// message was an HTTP response (and therefore must not be forwarded to local
// subscribers).
func (h *Hook) deliverHTTPResponse(pub *paho.Publish) bool {
	if !isHTTPResponseTopic(pub.Topic) {
		return false
	}

	var correlation string
	if pub.Properties != nil && len(pub.Properties.CorrelationData) > 0 {
		correlation = string(pub.Properties.CorrelationData)
	}
	if correlation == "" {
		// Fall back to the trailing topic segment, which carries the
		// correlation id in the reserved response subtree.
		levels := strings.Split(pub.Topic, "/")
		correlation = levels[len(levels)-1]
	}

	if !h.rpc.Deliver(correlation, mqttrpc.Response{Payload: pub.Payload, Properties: pub.Properties}) {
		h.Log.Warn("received HTTP response with no pending request",
			"topic", pub.Topic, "correlation", correlation)
	}
	return true
}

// globalTopic holds the three fixed segments of a topic in the global
// namespace, plus the local levels that follow them.
type globalTopic struct {
	Account   string
	Device    string
	Publisher string
	Local     []string
}

// parseGlobalTopic splits a global-namespace topic into its segments:
//
//	/<account>/<device>/<publisher>/<local...>
//
// The leading slash yields an empty first element, which is dropped, so the
// three fixed segments are the first three remaining levels. It reports false
// unless the topic is in the global namespace and carries all three.
func parseGlobalTopic(topic string) (globalTopic, bool) {
	if !strings.HasPrefix(topic, "/") {
		return globalTopic{}, false
	}

	levels := strings.Split(topic, "/")[1:]
	if len(levels) < 3 {
		return globalTopic{}, false
	}

	return globalTopic{
		Account:   levels[0],
		Device:    levels[1],
		Publisher: levels[2],
		Local:     levels[3:],
	}, true
}

// isHTTPResponseTopic reports whether topic belongs to the reserved HTTP
// response subtree:
//
//	/<account>/<deviceID>/<publisher>/_http-response/<correlation>
//
// The reserved segment is matched as an exact topic level rather than as a
// substring, which would misclassify unrelated topics that merely contain the
// segment elsewhere in their path.
func isHTTPResponseTopic(topic string) bool {
	t, ok := parseGlobalTopic(topic)
	if !ok {
		return false
	}

	// A valid response topic has a correlation segment after the reserved one.
	return len(t.Local) >= 2 && t.Local[0] == httpResponsePrefix
}

// isAllowedPublishTopic checks whether snapPublisher owns the given global topic.
func isAllowedPublishTopic(topic, snapPublisher string) bool {
	t, ok := parseGlobalTopic(topic)
	if !ok {
		return false
	}

	return t.Publisher == snapPublisher
}
