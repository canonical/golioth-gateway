package httpserver

import (
	"context"
	"fmt"
	"math"
	"net"
	"strconv"

	"github.com/cakturk/go-netstat/netstat"

	"github.com/canonical/connect-agent/internal/peercred"
	"github.com/canonical/connect-agent/internal/snapdclient"
)

// snapIdentifier resolves the publisher of the snap that opened a local TCP
// connection. It mirrors the MQTT path's identity model: a connection is
// mapped to a PID, the PID to a caller identity (snap or allow-listed system
// service via its cgroup), and the identity to a publisher segment via
// peercred.ResolvePublisher, the same resolver used by the MQTT auth hook.
type snapIdentifier struct {
	// connOwner maps a connection's remote address (the client's source
	// host:port) to the owning process PID and its UID.
	connOwner func(remoteAddr string) (pid int32, uid uint32, err error)
	// owner resolves a PID to a caller identity (snap or system service).
	owner func(pid int32) (peercred.Identity, error)
	// findSnap resolves a snap name to its store info.
	findSnap func(ctx context.Context, name string) (*snapdclient.SnapInfo, error)
}

// newSnapIdentifier returns a snapIdentifier wired to the real netstat, cgroup,
// and snapd lookups.
func newSnapIdentifier() *snapIdentifier {
	return &snapIdentifier{
		connOwner: ownerForRemoteAddr,
		owner:     peercred.Owner,
		findSnap:  snapdclient.Default().FindSnap,
	}
}

// identify returns the store publisher of the snap that owns the connection
// whose client-side address is remoteAddr (as reported by http.Request.RemoteAddr).
// It fails closed: any inability to attribute the connection to a snap is an error.
func (s *snapIdentifier) identify(ctx context.Context, remoteAddr string) (string, error) {
	pid, _, err := s.connOwner(remoteAddr)
	if err != nil {
		return "", fmt.Errorf("could not resolve PID for %s: %w", remoteAddr, err)
	}

	id, err := s.owner(pid)
	if err != nil {
		return "", fmt.Errorf("could not identify owner of pid %d: %w", pid, err)
	}

	publisher, err := peercred.ResolvePublisher(ctx, id, s.findSnap)
	if err != nil {
		return "", fmt.Errorf("could not resolve publisher for pid %d: %w", pid, err)
	}
	return publisher, nil
}

// ownerForRemoteAddr finds the PID and UID owning the local TCP socket whose
// local endpoint matches remoteAddr. From the server's point of view the
// client's RemoteAddr is the client socket's local address, so we match netstat
// entries by local port over both IPv4 and IPv6 loopback.
func ownerForRemoteAddr(remoteAddr string) (pid int32, uid uint32, err error) {
	host, portStr, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid remote address %q: %w", remoteAddr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return 0, 0, fmt.Errorf("invalid remote port %q: %w", portStr, err)
	}
	if port < 0 || port > math.MaxUint16 {
		return 0, 0, fmt.Errorf("remote port %d out of range", port)
	}
	localPort := uint16(port)
	ip := net.ParseIP(host)

	accept := func(e *netstat.SockTabEntry) bool {
		return e.LocalAddr != nil && e.LocalAddr.Port == localPort
	}

	var entries []netstat.SockTabEntry
	if v4, err := netstat.TCPSocks(accept); err == nil {
		entries = append(entries, v4...)
	}
	if v6, err := netstat.TCP6Socks(accept); err == nil {
		entries = append(entries, v6...)
	}

	for i := range entries {
		e := &entries[i]
		if e.Process == nil {
			continue
		}
		if ip != nil && e.LocalAddr.IP != nil && !ip.Equal(e.LocalAddr.IP) {
			continue
		}
		if e.Process.Pid < 0 || e.Process.Pid > math.MaxInt32 {
			return 0, 0, fmt.Errorf("pid %d out of range", e.Process.Pid)
		}
		return int32(e.Process.Pid), e.UID, nil
	}

	return 0, 0, fmt.Errorf("no process owns a socket with local port %d", port)
}
