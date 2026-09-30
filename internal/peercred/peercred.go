// Package peercred extracts peer credentials from Unix domain socket
// connections using the SO_PEERCRED socket option. This gives us the
// kernel-verified PID, UID, and GID of the connecting process.
package peercred

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// Cred holds the peer credentials extracted from a Unix connection.
type Cred struct {
	PID int32
	UID uint32
	GID uint32
}

// FromConn extracts SO_PEERCRED from a net.Conn. The conn must be a
// *net.UnixConn; otherwise an error is returned.
func FromConn(c net.Conn) (Cred, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return Cred{}, fmt.Errorf("peercred: expected *net.UnixConn, got %T", c)
	}

	raw, err := uc.SyscallConn()
	if err != nil {
		return Cred{}, fmt.Errorf("peercred: SyscallConn: %w", err)
	}

	var ucred *unix.Ucred
	var credErr error

	err = raw.Control(func(fd uintptr) {
		ucred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil {
		return Cred{}, fmt.Errorf("peercred: Control: %w", err)
	}
	if credErr != nil {
		return Cred{}, fmt.Errorf("peercred: GetsockoptUcred: %w", credErr)
	}

	return Cred{PID: ucred.Pid, UID: ucred.Uid, GID: ucred.Gid}, nil
}

// Identity describes the owner of a connection as derived from its control
// group. When IsSnap is true, Name is a confined snap name that must be
// resolved to a store publisher via snapd. When IsSnap is false, Name is the
// systemd unit name of an allow-listed system service (e.g. "snapd"), usable
// directly as a topic publisher segment.
type Identity struct {
	Name   string
	IsSnap bool
}

// allowedServices lists the systemd system services that may use the agent
// even though they are not confined snaps. They are keyed by unit name
// (without the ".service" suffix). Membership is the policy that lets a
// non-snap caller through; everything else fails closed.
var allowedServices = map[string]bool{
	"snapd": true,
}

// Owner reads /proc/<pid>/cgroup and classifies the process as either a
// confined snap or an allow-listed system service. It fails closed: a process
// that is neither yields an error.
func Owner(pid int32) (Identity, error) {
	path := fmt.Sprintf("/proc/%d/cgroup", pid)

	f, err := os.Open(path) // #nosec G304
	if err != nil {
		return Identity{}, fmt.Errorf("peercred: open %s: %w", path, err)
	}
	defer f.Close() //nolint:errcheck

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		// Each line looks like: 0::/system.slice/snap.mysnap.myservice.service
		if id, ok := parseCgroupIdentity(scanner.Text()); ok {
			return id, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return Identity{}, fmt.Errorf("peercred: read %s: %w", path, err)
	}

	return Identity{}, fmt.Errorf("peercred: pid %d is neither a snap nor an allow-listed service", pid)
}

// parseCgroupIdentity classifies a single cgroup line. It returns ok=false
// when the line identifies neither a confined snap nor an allow-listed
// system service.
func parseCgroupIdentity(line string) (Identity, bool) {
	if name := parseSnapFromCgroup(line); name != "" {
		return Identity{Name: name, IsSnap: true}, true
	}
	if name := parseServiceFromCgroup(line); name != "" && allowedServices[name] {
		return Identity{Name: name}, true
	}
	return Identity{}, false
}

// parseServiceFromCgroup extracts the systemd system-service unit name from a
// cgroup line, e.g. "0::/system.slice/snapd.service" → "snapd". It returns ""
// when the line does not name a system.slice service.
func parseServiceFromCgroup(line string) string {
	const slice = "system.slice/"
	i := strings.Index(line, slice)
	if i < 0 {
		return ""
	}

	// Take the leaf segment after system.slice/ and require a .service unit.
	rest := strings.TrimSpace(line[i+len(slice):])
	if j := strings.LastIndexByte(rest, '/'); j >= 0 {
		rest = rest[j+1:]
	}
	name, ok := strings.CutSuffix(rest, ".service")
	if !ok {
		return ""
	}
	return name
}

// parseSnapFromCgroup extracts the snap name from a single cgroup line.
// It looks for a path segment matching "snap.<name>.<rest>".
func parseSnapFromCgroup(line string) string {
	// Find "snap." anywhere in the line.
	i := strings.Index(line, "snap.")
	if i < 0 {
		return ""
	}

	// Extract from "snap." onward and split by '.'
	// e.g. "snap.mysnap.myservice.service" → ["snap", "mysnap", "myservice", "service"]
	after := line[i:]
	// Trim at any path separator or whitespace after our segment.
	if j := strings.IndexByte(after, '/'); j >= 0 {
		after = after[:j]
	}

	parts := strings.SplitN(after, ".", 3)
	if len(parts) < 3 {
		return ""
	}

	return parts[1]
}
