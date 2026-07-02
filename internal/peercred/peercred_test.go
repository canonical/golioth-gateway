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

func TestOwner(t *testing.T) {
	t.Run("current process", func(t *testing.T) {
		// The outcome depends on the environment the test runs in (the binary
		// may itself be confined by a snap, e.g. a snap-packaged editor), so
		// just exercise the path without asserting a specific identity.
		id, err := peercred.Owner(int32(os.Getpid()))
		t.Logf("owner of current process: %+v (err: %v)", id, err)
	})

	t.Run("invalid PID", func(t *testing.T) {
		if _, err := peercred.Owner(-1); err == nil {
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

func TestParseServiceFromCgroup(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{"snapd", "0::/system.slice/snapd.service", "snapd"},
		{"nested slice", "0::/system.slice/system-foo.slice/bar.service", "bar"},
		{"not a service", "0::/system.slice/some.scope", ""},
		{"user slice", "0::/user.slice/user-1000.slice/session-1.scope", ""},
		{"empty line", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := peercred.ParseServiceFromCgroup(tt.line); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseCgroupIdentity(t *testing.T) {
	tests := []struct {
		name   string
		line   string
		wantID peercred.Identity
		wantOK bool
	}{
		{"snap", "0::/system.slice/snap.mysnap.svc.service", peercred.Identity{Name: "mysnap", IsSnap: true}, true},
		{"allow-listed service", "0::/system.slice/snapd.service", peercred.Identity{Name: "snapd"}, true},
		{"service not allow-listed", "0::/system.slice/cron.service", peercred.Identity{}, false},
		{"neither", "0::/user.slice/user-1000.slice/session-1.scope", peercred.Identity{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotID, gotOK := peercred.ParseCgroupIdentity(tt.line)
			if gotID != tt.wantID || gotOK != tt.wantOK {
				t.Fatalf("got (%+v, %v), want (%+v, %v)", gotID, gotOK, tt.wantID, tt.wantOK)
			}
		})
	}
}
