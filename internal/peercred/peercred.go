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

// SnapName reads /proc/<pid>/cgroup and extracts the snap name from the
// cgroup path. Snap processes have a cgroup entry containing "snap.<name>."
// (e.g. /system.slice/snap.mysnap.myservice.service).
//
// Returns an empty string (not an error) when the process is not a snap.
func SnapName(pid int32) (string, error) {
	path := fmt.Sprintf("/proc/%d/cgroup", pid)

	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("peercred: open %s: %w", path, err)
	}
	defer f.Close() //nolint:errcheck

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		// Each line looks like: 0::/system.slice/snap.mysnap.myservice.service
		line := scanner.Text()
		name := parseSnapFromCgroup(line)
		if name != "" {
			return name, nil
		}
	}

	return "", scanner.Err()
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
