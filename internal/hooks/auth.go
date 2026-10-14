package hooks

import (
	"errors"
	"fmt"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/canonical/connect-agent/internal/peercred"
)

// OnConnectAuthenticate identifies the connecting snap using kernel-verified
// peer credentials from the Unix domain socket. The peer PID is resolved to a
// snap name via its cgroup, then verified against the snapd API to determine
// the store publisher. Sideloaded snaps with no store publisher are assigned
// the reserved peercred.LocalPublisher namespace; a store snap that resolves to that
// reserved namespace is rejected.
func (h *Hook) OnConnectAuthenticate(cl *mochi.Client, pk packets.Packet) bool {
	cred, err := peercred.FromConn(cl.Net.Conn)
	if err != nil {
		h.Log.Error("connection rejected: failed to get peer credentials", "error", err)
		return false
	}

	id, err := h.ownerFn(cred.PID)
	if err != nil {
		h.Log.Error("connection rejected: failed to resolve caller identity from PID",
			"pid", cred.PID, "error", err)
		return false
	}

	publisher, err := peercred.ResolvePublisher(h.ctx, id, h.snapd.FindSnap)
	if errors.Is(err, peercred.ErrReservedPublisher) {
		h.Log.Warn("connection rejected: store publisher uses the reserved local namespace",
			"snap", id.Name, "pid", cred.PID, "uid", cred.UID)
		return false
	}
	if err != nil {
		h.Log.Error("connection rejected: failed to resolve publisher",
			"name", id.Name, "pid", cred.PID, "error", err)
		return false
	}

	h.snapPublishersMu.Lock()
	h.snapPublishers[cl.ID] = snapPublisherEntry{publisher: publisher, client: cl}
	h.snapPublishersMu.Unlock()

	h.Log.Info("authenticated connection",
		"name", id.Name, "is_snap", id.IsSnap, "publisher", publisher,
		"pid", cred.PID, "uid", cred.UID)
	return true
}

// OnDisconnect cleans up the cached publisher when a client disconnects.
// It only removes the entry when it belongs to this specific connection,
// guarding against the race where a fast reconnection's OnConnectAuthenticate
// runs before the old connection's OnDisconnect.
func (h *Hook) OnDisconnect(cl *mochi.Client, err error, expire bool) {
	h.snapPublishersMu.Lock()
	if entry, ok := h.snapPublishers[cl.ID]; ok && entry.client == cl {
		delete(h.snapPublishers, cl.ID)
	}
	h.snapPublishersMu.Unlock()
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

// snapPublisher returns the cached publisher string for a client, or an error
// if the client was not previously authenticated.
func (h *Hook) snapPublisher(clientID string) (string, error) {
	h.snapPublishersMu.RLock()
	entry, ok := h.snapPublishers[clientID]
	h.snapPublishersMu.RUnlock()
	if !ok {
		return "", fmt.Errorf("could not find cached publisher for client %s", clientID)
	}
	return entry.publisher, nil
}

// isAllowedSubscription verifies that a snap may subscribe to a global topic.
// Within this device's own account it enforces that the topic's publisher
// segment matches the connecting snap's publisher, preserving inter-snap
// isolation between publishers that share the device. Subscriptions targeting
// another account's namespace (for example a cross-account rule granted through
// TMS) skip that check and are authorized by the broker via OpenFGA instead.
//
// There is deliberately no anti-impersonation check on the publisher segment:
// within the account the ownership check below already subsumes it, and across
// accounts it would reject the very cross-account grants TMS exists to issue.
// Impersonation is a publish-side concern, enforced by isAllowedPublishTopic.
func (h *Hook) isAllowedSubscription(topic, snapPublisher string) bool {
	t, ok := parseGlobalTopic(topic)
	if !ok {
		h.Log.Warn("global topic missing account/device/publisher segments", "topic", topic)
		return false
	}

	// Cross-account subscriptions target a different account's namespace and are
	// authorized by the broker (OpenFGA), e.g. a rule granted via TMS. The
	// publisher-ownership check below only enforces inter-snap isolation within
	// this device's own account, so it does not apply to foreign accounts.
	if t.Account != h.accountNamespace() {
		return true
	}

	if t.Publisher != snapPublisher {
		h.Log.Warn("topic not allowed for subscription", "topic", topic)
		return false
	}
	return true
}
