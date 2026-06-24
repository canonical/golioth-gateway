package hooks

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/canonical/connect-agent/internal/peercred"
)

const publisherCacheTTL = 5 * time.Minute

// localPublisher is the reserved publisher segment assigned to every sideloaded
// (--dangerous/devmode) snap, which has no store publisher. Collapsing all such
// snaps into a single reserved namespace makes store-publisher impersonation
// structurally impossible: a sideloaded snap can never land on a real
// publisher's segment, regardless of its snap name. The trade-off is that
// sideloaded snaps are not isolated from one another; this is acceptable as
// they are developer-controlled snaps installed outside store publisher
// governance. The name is reserved in both directions: a confined snap whose
// store publisher resolves to this value is rejected so the namespace cannot
// be claimed from the store side either.
const localPublisher = "local"

// OnConnectAuthenticate identifies the connecting snap using kernel-verified
// peer credentials from the Unix domain socket. The peer PID is resolved to a
// snap name via its cgroup, then verified against the snapd API to determine
// the store publisher. Sideloaded snaps with no store publisher are assigned
// the reserved localPublisher namespace; a store snap that resolves to that
// reserved namespace is rejected.
func (h *Hook) OnConnectAuthenticate(cl *mochi.Client, pk packets.Packet) bool {
	cred, err := peercred.FromConn(cl.Net.Conn)
	if err != nil {
		h.Log.Error("connection rejected: failed to get peer credentials", "error", err)
		return false
	}

	snapName, err := h.snapNameFn(cred.PID)
	if err != nil {
		h.Log.Error("connection rejected: failed to resolve snap name from PID",
			"pid", cred.PID, "error", err)
		return false
	}

	if snapName == "" {
		h.Log.Warn("connection rejected: process is not a snap",
			"pid", cred.PID, "uid", cred.UID)
		return false
	}

	client := h.snapd
	info, err := client.FindSnap(snapName)
	if err != nil {
		h.Log.Error("failed to verify snap", "snap", snapName, "error", err)
		return false
	}

	publisher := cmp.Or(info.Publisher.Username, info.Publisher.ID)
	switch publisher {
	case "":
		// Sideloaded snaps (--dangerous/devmode) have no store publisher
		publisher = localPublisher
	case localPublisher:
		// A confined snap must never claim the reserved local namespace.
		h.Log.Warn("connection rejected: store publisher uses the reserved local namespace",
			"snap", snapName, "publisher", publisher, "pid", cred.PID, "uid", cred.UID)
		return false
	}

	h.snapPublishersMu.Lock()
	h.snapPublishers[cl.ID] = snapPublisherEntry{publisher: publisher, client: cl}
	h.snapPublishersMu.Unlock()

	h.Log.Info("authenticated snap connection",
		"snap", snapName, "publisher", publisher,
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
// It rejects topics whose publisher segment matches a known store account
// (anti-impersonation). For subscriptions within this device's own account it
// also enforces that the topic's publisher segment matches the connecting
// snap's publisher, preserving inter-snap isolation between publishers that
// share the device. Subscriptions targeting another account's namespace (for
// example a cross-account rule granted through TMS) skip the publisher-ownership
// check and are authorized by the broker via OpenFGA instead.
func (h *Hook) isAllowedSubscription(topic, snapPublisher string) bool {
	levels := strings.Split(topic, "/")[1:]
	if len(levels) < 2 {
		h.Log.Warn("global topic missing publisher/device segments", "topic", topic)
		return false
	}

	publisherID := levels[1]

	// Reject if the publisher ID matches a known store account; this prevents
	// impersonation of known publishers.
	if h.lookupPublisherKnown(publisherID) {
		h.Log.Info("publisher is a registered store account", "publisher", publisherID)
		return false
	}

	// Cross-account subscriptions target a different account's namespace and are
	// authorized by the broker (OpenFGA), e.g. a rule granted via TMS. The
	// publisher-ownership check below only enforces inter-snap isolation within
	// this device's own account, so it does not apply to foreign accounts.
	if levels[0] != h.accountNamespace() {
		return true
	}

	if !isAllowedPublishTopic(topic, snapPublisher) {
		h.Log.Warn("topic not allowed for subscription", "topic", topic)
		return false
	}
	return true
}

// lookupPublisherKnown checks whether publisherID is a known store account,
// using a TTL cache to avoid repeated snapd API calls.
func (h *Hook) lookupPublisherKnown(publisherID string) bool {
	h.publisherCacheMu.RLock()
	entry, ok := h.publisherCache[publisherID]
	h.publisherCacheMu.RUnlock()

	if ok && time.Since(entry.checked) < publisherCacheTTL {
		return entry.known
	}

	known := h.isKnownAccount(publisherID)

	h.publisherCacheMu.Lock()
	h.publisherCache[publisherID] = publisherCacheEntry{known: known, checked: time.Now()}
	h.publisherCacheMu.Unlock()

	return known
}

// isKnownAccount queries snapd to check if publisherID matches a registered
// store account by username or account-id.
func (h *Hook) isKnownAccount(publisherID string) bool {
	for _, key := range []string{"username", "account-id"} {
		results, err := h.snapd.KnownAssertions("account", map[string]string{key: publisherID})
		if err == nil && len(results) > 0 {
			return true
		}
	}
	return false
}
