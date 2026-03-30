package hooks

import (
	"fmt"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cakturk/go-netstat/netstat"
	mochi "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/canonical/telemagent/internal/snapdclient"
)

const publisherCacheTTL = 5 * time.Minute

// OnConnectAuthenticate verifies that the connecting client is a snap by
// inspecting the process that owns the TCP connection. The snap identity is
// cached so that subsequent hooks (publish, subscribe) don't need to re-scan
// /proc, which avoids race conditions with short-lived clients.
func (h *Hook) OnConnectAuthenticate(cl *mochi.Client, pk packets.Packet) bool {
	snapPublisher, snapName, err := snapInfoFromConn(cl.Net.Conn.RemoteAddr().String())
	if err != nil {
		h.Log.Error("could not get snap info", "error", err)
		return false
	}

	h.snapClientsMu.Lock()
	h.snapClients[cl.ID] = snapInfo{publisher: snapPublisher, name: snapName}
	h.snapClientsMu.Unlock()

	h.Log.Info("authenticated snap connection", "snap", snapName, "publisher", snapPublisher)
	return true
}

// OnDisconnect cleans up cached snap info when a client disconnects.
func (h *Hook) OnDisconnect(cl *mochi.Client, err error, expire bool) {
	h.snapClientsMu.Lock()
	delete(h.snapClients, cl.ID)
	h.snapClientsMu.Unlock()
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

// getSnapInfo returns the cached snap identity for a client, or an error
// if the client was not previously authenticated.
func (h *Hook) getSnapInfo(clientID string) (snapInfo, error) {
	h.snapClientsMu.RLock()
	info, ok := h.snapClients[clientID]
	h.snapClientsMu.RUnlock()
	if !ok {
		return snapInfo{}, fmt.Errorf("could not find cached snap info for client %s", clientID)
	}
	return info, nil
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

	results, err := client.KnownAssertions("account", map[string]string{"username": publisherID})
	if err == nil && len(results) > 0 {
		return true
	}

	results, err = client.KnownAssertions("account", map[string]string{"account-id": publisherID})
	return err == nil && len(results) > 0
}

// snapInfoFromConn identifies the snap that owns a TCP connection by looking
// up the remote address in /proc's network tables.
func snapInfoFromConn(addr string) (publisher, snapName string, err error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("could not split host/port: %w", err)
	}

	port64, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return "", "", fmt.Errorf("could not parse port %q: %w", portStr, err)
	}

	port := uint16(port64)
	ip := net.ParseIP(host)

	matchAddr := func(s *netstat.SockTabEntry) bool {
		return s.LocalAddr.IP.Equal(ip) && s.LocalAddr.Port == port
	}

	connsTCP, err := netstat.TCPSocks(matchAddr)
	if err != nil {
		return "", "", fmt.Errorf("could not read TCP sockets: %w", err)
	}

	connsTCP6, err := netstat.TCP6Socks(matchAddr)
	if err != nil {
		return "", "", fmt.Errorf("could not read TCP6 sockets: %w", err)
	}

	conns := append(connsTCP, connsTCP6...)
	if len(conns) != 1 {
		return "", "", fmt.Errorf("expected 1 matching connection, found %d", len(conns))
	}

	if conns[0].Process == nil {
		return "", "", fmt.Errorf("process info is nil for connection %s", addr)
	}

	return snapInfoFromPID(conns[0].Process.Pid)
}

// snapInfoFromPID resolves a PID to its snap name and publisher by reading
// /proc/<pid>/exe and querying the snapd API.
func snapInfoFromPID(pid int) (publisher, snapName string, err error) {
	procPath := path.Join("/proc", strconv.Itoa(pid), "exe")

	execPath, err := os.Readlink(procPath)
	if err != nil {
		return "", "", fmt.Errorf("could not read proc exe link: %w", err)
	}

	// execPath has the form /snap/<name>/... for snaps.
	levels := strings.Split(execPath, "/")[1:]
	if len(levels) < 2 || levels[0] != "snap" {
		return "", "", fmt.Errorf("executable %s is not inside a snap", execPath)
	}
	snapName = levels[1]

	client := snapdclient.Default()
	info, err := client.FindSnap(snapName)
	if err != nil {
		return "", "", fmt.Errorf("could not query snap info for %s: %w", snapName, err)
	}

	switch {
	case info.Publisher.Username != "":
		publisher = info.Publisher.Username
	case info.Publisher.ID != "":
		publisher = info.Publisher.ID
	default:
		// Sideloaded snaps (--dangerous) have no publisher info; use the
		// snap name so that topic namespacing still works.
		publisher = snapName
	}

	return publisher, snapName, nil
}
