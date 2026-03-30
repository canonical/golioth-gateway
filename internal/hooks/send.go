package hooks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/canonical/mqtt.golang/paho"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/canonical/telemagent/internal/snapdclient"
	"github.com/canonical/telemagent/internal/utils"
)

// OnSubscribe rewrites local topic names into the global namespace and
// subscribes to them on the remote broker. Topics already in the global
// namespace (starting with '/') are validated against the snap publisher.
func (h *Hook) OnSubscribe(cl *mochi.Client, pk packets.Packet) packets.Packet {
	info, err := h.getSnapInfo(cl.ID)
	if err != nil {
		h.Log.Warn("could not get snap publisher", "error", err)
		return packets.Packet{Filters: packets.Subscriptions{{Filter: ErrorTopic}}}
	}

	for i := range pk.Filters {
		filter := &pk.Filters[i]

		filter.Filter = h.resolveSubscribeTopic(filter.Filter, info.publisher)
		if filter.Filter == DeniedTopic || filter.Filter == ErrorTopic {
			continue
		}

		if err := h.subscribeRemote(filter.Filter); err != nil {
			h.Log.Error("failed to subscribe on remote broker",
				"topic", filter.Filter, "error", err)
		}
	}

	return pk
}

// resolveSubscribeTopic converts a local topic to the global namespace or
// validates an already-global topic. Returns DeniedTopic on policy violations.
func (h *Hook) resolveSubscribeTopic(topic, snapPublisher string) string {
	// Global namespace topics start with '/'.
	if topic[0] == '/' {
		if !checkPublisher(topic, snapPublisher, h.Log) {
			return DeniedTopic
		}
		return topic
	}

	if topic[0] == '$' {
		h.Log.Error("local namespace topics cannot start with $", "topic", topic)
		return DeniedTopic
	}

	globalTopic := fmt.Sprintf("/%s/+/%s/%s", h.config.Cfg.Email, snapPublisher, topic)
	h.Log.Info("converted topic to global namespace", "local", topic, "global", globalTopic)
	return globalTopic
}

// subscribeRemote subscribes to a topic on the remote broker with QoS 2.
func (h *Hook) subscribeRemote(topic string) error {
	_, err := h.config.mqttClient.Subscribe(context.Background(), &paho.Subscribe{
		Subscriptions: []paho.SubscribeOptions{
			{Topic: topic, QoS: 2},
		},
	})
	return err
}

// OnACLCheck enforces access control on topics. Publishing is always allowed;
// reads on sentinel topics (ErrorTopic, DeniedTopic) are rejected.
func (h *Hook) OnACLCheck(cl *mochi.Client, topic string, write bool) bool {
	if write {
		return true
	}

	if topic == ErrorTopic || topic == DeniedTopic {
		h.Log.Info("topic rejected", "topic", topic)
		return false
	}

	return true
}

// OnPublish handles message publishing from local snaps to the remote broker.
// Local topics are rewritten into the global namespace before forwarding.
func (h *Hook) OnPublish(cl *mochi.Client, pk packets.Packet) (packets.Packet, error) {
	if cl.Net.Inline {
		return pk, nil
	}

	info, err := h.getSnapInfo(cl.ID)
	if err != nil {
		h.Log.Warn("could not get snap publisher", "error", err)
		return packets.Packet{}, errors.New("failed to get snap publisher")
	}

	pk.TopicName, err = h.resolvePublishTopic(pk.TopicName, info.publisher)
	if err != nil {
		return packets.Packet{}, err
	}

	if err := h.publishRemote(pk); err != nil {
		return packets.Packet{}, fmt.Errorf("publishing to remote broker: %w", err)
	}

	// Return an error so the local server does not also deliver the message
	// to other local subscribers — only the remote broker should receive it.
	return packets.Packet{}, errors.New("client won't publish")
}

// resolvePublishTopic converts a local topic to the global namespace or
// validates an already-global topic for publishing.
func (h *Hook) resolvePublishTopic(topic, snapPublisher string) (string, error) {
	// Global namespace: validate the publisher owns the topic.
	if topic[0] == '/' {
		allowed, err := isAllowedTopic(topic, snapPublisher)
		if err != nil || !allowed {
			h.Log.Warn("topic not allowed for publishing", "topic", topic)
			return DeniedTopic, nil
		}
		return topic, nil
	}

	if topic[0] == '$' {
		h.Log.Error("local namespace topic cannot start with $", "topic", topic)
		return "", errors.New("local namespace topic cannot start with $")
	}

	deviceID, err := utils.GetDeviceID()
	if err != nil {
		h.Log.Warn("could not determine device ID", "error", err)
	}

	globalTopic := fmt.Sprintf("/%s/%s/%s/%s", h.config.Cfg.Email, deviceID, snapPublisher, topic)
	h.Log.Info("converted publish topic to global namespace",
		"local", topic, "global", globalTopic, "publisher", snapPublisher)
	return globalTopic, nil
}

// publishRemote forwards a packet to the remote broker with QoS 2.
func (h *Hook) publishRemote(pk packets.Packet) error {
	_, err := h.config.mqttClient.Publish(context.Background(), &paho.Publish{
		QoS:     2,
		Topic:   pk.TopicName,
		Payload: pk.Payload,
		Retain:  pk.FixedHeader.Retain,
	})
	return err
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

	info, err := h.getSnapInfo(cl.ID)
	if err != nil {
		h.Log.Warn("could not get snap publisher", "error", err)
		return pk
	}

	deviceID, err := utils.GetDeviceID()
	if err != nil {
		h.Log.Warn("could not determine device ID", "error", err)
	}

	// Strip the prefix only when the message is addressed to this device/publisher.
	if deviceID == levels[1] && info.publisher == levels[2] {
		levels = levels[3:]
	}

	pk.TopicName = strings.Join(levels, "/")
	h.Log.Info("stripped global namespace from topic", "result", pk.TopicName)

	return pk
}

// isAllowedTopic checks whether snapPublisher owns the given global topic.
// Global topics have the structure: /<email>/<deviceID>/<publisher>/<local...>
func isAllowedTopic(topic, snapPublisher string) (bool, error) {
	levels := strings.Split(topic, "/")[1:]
	if len(levels) < 2 {
		return false, fmt.Errorf("invalid topic: missing publisher segment")
	}
	return levels[1] == snapPublisher, nil
}

// checkPublisher validates that a global topic belongs to the connecting snap
// and verifies the publisher identity against the snap store.
func checkPublisher(topic, snapPublisher string, logger *slog.Logger) bool {
	levels := strings.Split(topic, "/")[1:]
	if len(levels) < 2 {
		logger.Warn("global topic missing publisher/device segments", "topic", topic)
		return false
	}

	publisherID := levels[1]
	client := snapdclient.New()

	// Reject if the publisher username already matches a store account; this
	// prevents impersonation of known publishers.
	results, err := client.KnownAssertions("account", map[string]string{"username": publisherID})
	if err == nil && len(results) > 0 {
		logger.Info("publisher username is registered at the store", "publisher", publisherID)
		return false
	}

	// Verify by account-id as a fallback.
	results, err = client.KnownAssertions("account", map[string]string{"account-id": publisherID})
	if err != nil || len(results) == 0 {
		logger.Warn("could not verify publisher identity", "publisher", publisherID, "error", err)
	} else {
		logger.Info("publisher account-id verified", "publisher", publisherID)
	}

	allowed, err := isAllowedTopic(topic, snapPublisher)
	if err != nil || !allowed {
		logger.Warn("topic not allowed for subscription", "topic", topic)
		return false
	}
	return true
}
