// Package utils provides helper functions for snap identification and device
// identity lookup using the snapd REST API.
package utils

import (
	"context"
	"fmt"
	"math"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cakturk/go-netstat/netstat"

	"github.com/canonical/telemagent/internal/snapdclient"
)

const (
	// retryBaseDelay is the base delay between serial assertion retries.
	retryBaseDelay = 500 * time.Millisecond
	// maxRetries is the number of attempts for serial assertion queries.
	maxRetries = 5
)

// getSnapNamePublisherIDFromPID resolves a PID to its snap name and publisher
// by reading /proc/<pid>/exe and querying the snapd API.
func getSnapNamePublisherIDFromPID(pid int) (publisher, snapName string, err error) {
	procPath := path.Join("/proc", strconv.Itoa(pid), "exe")

	execPath, err := os.Readlink(procPath)
	if err != nil {
		return "", "", fmt.Errorf("reading proc exe link: %w", err)
	}

	// execPath has the form /snap/<name>/... for snaps.
	levels := strings.Split(execPath, "/")[1:]
	if len(levels) < 2 || levels[0] != "snap" {
		return "", "", fmt.Errorf("executable %s is not inside a snap", execPath)
	}
	snapName = levels[1]

	client := snapdclient.New()
	snapInfo, err := client.FindSnap(snapName)
	if err != nil {
		return "", "", fmt.Errorf("querying snap info for %s: %w", snapName, err)
	}

	publisher = snapInfo.Publisher.Username
	if publisher == "" {
		publisher = snapInfo.Publisher.ID
	}
	// Sideloaded snaps (--dangerous) have no publisher info; use the snap
	// name so that topic namespacing still works.
	if publisher == "" {
		publisher = snapName
	}
	return publisher, snapName, nil
}

// GetSnapInfoFromConn identifies the snap that owns a TCP connection by
// looking up the remote address in /proc's network tables.
func GetSnapInfoFromConn(addr string) (publisher, snapName string, err error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("splitting host/port: %w", err)
	}

	port64, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return "", "", fmt.Errorf("parsing port %q: %w", portStr, err)
	}
	port := uint16(port64)
	ip := net.ParseIP(host)

	matchAddr := func(s *netstat.SockTabEntry) bool {
		return s.LocalAddr.IP.Equal(ip) && s.LocalAddr.Port == port
	}

	connsTCP, err := netstat.TCPSocks(matchAddr)
	if err != nil {
		return "", "", fmt.Errorf("reading TCP sockets: %w", err)
	}

	connsTCP6, err := netstat.TCP6Socks(matchAddr)
	if err != nil {
		return "", "", fmt.Errorf("reading TCP6 sockets: %w", err)
	}

	conns := append(connsTCP, connsTCP6...)
	if len(conns) != 1 {
		return "", "", fmt.Errorf("expected 1 matching connection, found %d", len(conns))
	}

	if conns[0].Process == nil {
		return "", "", fmt.Errorf("process info is nil for connection %s", addr)
	}

	return getSnapNamePublisherIDFromPID(conns[0].Process.Pid)
}

// fetchSerialAssertions queries the snapd API for serial assertions with
// exponential back-off retries.
func fetchSerialAssertions() ([]snapdclient.Assertion, error) {
	client := snapdclient.New()

	var assertions []snapdclient.Assertion
	var err error
	for i := 0; i < maxRetries; i++ {
		assertions, err = client.KnownAssertions("serial", nil)
		if err == nil && len(assertions) > 0 {
			return assertions, nil
		}
		time.Sleep(retryBaseDelay * time.Duration(math.Pow(2, float64(i))))
	}

	if err != nil {
		return nil, fmt.Errorf("fetching serial assertions after %d retries: %w", maxRetries, err)
	}
	return nil, fmt.Errorf("no serial assertions returned after %d retries", maxRetries)
}

// GetDeviceID retrieves a composite device identifier (serial.model.brand-id)
// from the local snapd daemon's serial assertion.
func GetDeviceID() (string, error) {
	assertions, err := fetchSerialAssertions()
	if err != nil {
		return "", err
	}

	h := assertions[0].Headers
	return h["serial"] + "." + h["model"] + "." + h["brand-id"], nil
}

// GetBrandAccount retrieves the brand-id from the device's serial assertion.
func GetBrandAccount() (string, error) {
	assertions, err := fetchSerialAssertions()
	if err != nil {
		return "", err
	}
	return assertions[0].Headers["brand-id"], nil
}

// NetPipe creates a pair of connected TCP connections for testing.
func NetPipe(ctx context.Context) (net.Conn, net.Conn, error) {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, fmt.Errorf("listening: %w", err)
	}
	defer l.Close()

	var d net.Dialer
	userCon, err := d.DialContext(ctx, "tcp", l.Addr().String())
	if err != nil {
		return nil, nil, fmt.Errorf("dialing: %w", err)
	}

	ourCon, err := l.Accept()
	if err != nil {
		userCon.Close()
		return nil, nil, fmt.Errorf("accepting: %w", err)
	}

	return userCon, ourCon, nil
}

// CheckPublisherIdentity verifies whether a publisher username or account-id
// is registered in the snap store using the snapd REST API.
func CheckPublisherIdentity(publisherID string) (bool, error) {
	client := snapdclient.New()

	// Try by username first.
	results, err := client.KnownAssertions("account", map[string]string{"username": publisherID})
	if err == nil && len(results) > 0 {
		return true, nil
	}

	// Try by account-id.
	results, err = client.KnownAssertions("account", map[string]string{"account-id": publisherID})
	if err == nil && len(results) > 0 {
		return true, nil
	}

	return false, fmt.Errorf("could not verify publisher %s", publisherID)
}
