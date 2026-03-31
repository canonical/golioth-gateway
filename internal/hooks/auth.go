package hooks

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/canonical/telemagent/internal/snapdclient"
)

const publisherCacheTTL = 5 * time.Minute

// OnConnectAuthenticate verifies that the connecting client is a locally
// installed snap by looking up the MQTT username (expected to be the snap
// name) via the snapd API. The snap's publisher identity is resolved from
// snapd and cached for use by subsequent hooks.
func (h *Hook) OnConnectAuthenticate(cl *mochi.Client, pk packets.Packet) bool {
	snapName := string(pk.Connect.Username)
	if snapName == "" {
		h.Log.Warn("connection rejected: no MQTT username provided")
		return false
	}

	client := snapdclient.Default()
	info, err := client.FindSnap(snapName)
	if err != nil {
		h.Log.Error("could not verify snap", "snap", snapName, "error", err)
		return false
	}

	// Sideloaded snaps (--dangerous) have no publisher info; fall back to
	// the snap name so that topic namespacing still works.
	publisher := cmp.Or(info.Publisher.Username, info.Publisher.ID, snapName)

	h.snapPublishersMu.Lock()
	h.snapPublishers[cl.ID] = publisher
	h.snapPublishersMu.Unlock()

	h.Log.Info("authenticated snap connection", "snap", snapName, "publisher", publisher)
	return true
}

// OnDisconnect cleans up the cached publisher when a client disconnects.
func (h *Hook) OnDisconnect(cl *mochi.Client, err error, expire bool) {
	h.snapPublishersMu.Lock()
	delete(h.snapPublishers, cl.ID)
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
	publisher, ok := h.snapPublishers[clientID]
	h.snapPublishersMu.RUnlock()
	if !ok {
		return "", fmt.Errorf("could not find cached publisher for client %s", clientID)
	}
	return publisher, nil
}

// checkPublisher validates that a global topic belongs to the connecting snap
// and verifies the publisher identity against the snap store.
func (h *Hook) checkPublisher(topic, snapPublisher string) bool {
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
	client := snapdclient.Default()
	for _, key := range []string{"username", "account-id"} {
		results, err := client.KnownAssertions("account", map[string]string{key: publisherID})
		if err == nil && len(results) > 0 {
			return true
		}
	}
	return false
}
