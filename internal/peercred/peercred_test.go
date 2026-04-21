package peercred_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/canonical/connect-agent/internal/peercred"
)

// unixConnPair creates a connected Unix socket pair and returns the
// server-side and client-side connections. Both are cleaned up at test end.
func unixConnPair(t *testing.T) (server, client net.Conn) {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "test.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() }) //nolint:errcheck

	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()

	cl, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { cl.Close() }) //nolint:errcheck

	srv := <-accepted
	if srv != nil {
		t.Cleanup(func() { srv.Close() }) //nolint:errcheck
	}
	return srv, cl
}

func TestFromConn(t *testing.T) {
	t.Run("rejects non-Unix conn", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close() //nolint:errcheck

		go func() {
			c, _ := ln.Accept()
			if c != nil {
				c.Close() //nolint:errcheck
			}
		}()

		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close() //nolint:errcheck

		if _, err := peercred.FromConn(conn); err == nil {
			t.Fatal("expected error for non-Unix conn")
		}
	})

	t.Run("returns credentials for Unix socket", func(t *testing.T) {
		serverConn, _ := unixConnPair(t)

		cred, err := peercred.FromConn(serverConn)
		if err != nil {
			t.Fatalf("FromConn: %v", err)
		}
		if cred.PID <= 0 {
			t.Fatalf("expected positive PID, got %d", cred.PID)
		}
		if cred.UID != uint32(os.Getuid()) {
			t.Fatalf("got UID %d, want %d", cred.UID, os.Getuid())
		}
	})
}

func TestSnapName(t *testing.T) {
	t.Run("current process", func(t *testing.T) {
		name, err := peercred.SnapName(int32(os.Getpid()))
		if err != nil {
			t.Fatalf("SnapName: %v", err)
		}
		t.Logf("snap name for current process: %q", name)
	})

	t.Run("invalid PID", func(t *testing.T) {
		if _, err := peercred.SnapName(-1); err == nil {
			t.Fatal("expected error for invalid PID")
		}
	})
}

func TestParseSnapFromCgroup(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{"systemd service", "0::/system.slice/snap.mysnap.myservice.service", "mysnap"},
		{"user scope", "0::/user.slice/user-1000.slice/user@1000.service/snap.hello-world.hello.1234abcd.scope", "hello-world"},
		{"no snap", "0::/user.slice/user-1000.slice/session-1.scope", ""},
		{"empty line", "", ""},
		{"snap prefix only", "0::/snap.incomplete", ""},
		{"nested path after snap", "0::/system.slice/snap.connect-agent.daemon.service/extra", "connect-agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := peercred.ParseSnapFromCgroup(tt.line); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}
