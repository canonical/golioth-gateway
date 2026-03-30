package hooks

import (
	"context"

	"github.com/canonical/mqtt.golang/autopaho"
	"github.com/canonical/mqtt.golang/paho"
)

// OnStarted is called when the local MQTT server starts. It establishes
// the connection to the remote MQTT broker and registers a handler that
// forwards inbound remote messages to local subscribers.
func (h *Hook) OnStarted() {
	h.config.mqttConfig.OnPublishReceived = append(
		h.config.mqttConfig.OnPublishReceived,
		func(pr paho.PublishReceived) (bool, error) {
			if err := h.config.Server.Publish(pr.Packet.Topic, pr.Packet.Payload, pr.Packet.Retain, pr.Packet.QoS); err != nil {
				return false, err
			}
			h.Log.Info("forwarded message from remote broker to local subscribers", "topic", pr.Packet.Topic)
			return true, nil
		},
	)

	ctx := context.Background()

	c, err := autopaho.NewConnection(ctx, h.config.mqttConfig)
	if err != nil {
		h.Log.Error("could not connect to remote broker", "error", err)
		return
	}
	h.config.mqttClient = c

	if err := h.config.mqttClient.AwaitConnection(ctx); err != nil {
		h.Log.Error("timed out waiting for remote broker connection", "error", err)
	}
}
