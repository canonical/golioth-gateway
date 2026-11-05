package http_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/canonical/golioth-gateway/internal/pouch"
	pouchhttp "github.com/canonical/golioth-gateway/internal/pouch/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTransport(srv *httptest.Server) *pouchhttp.DeviceTransport {
	return &pouchhttp.DeviceTransport{
		Client:         srv.Client(),
		Address:        srv.URL,
		BrokerCertPath: "cert",
		DeviceCertPath: "device",
		UplinkPath:     "uplink",
	}
}

// TestReadBrokerCertificate covers the shared GET-and-read path: a normal body,
// a non-2xx response, and the 64 KiB read cap.
func TestReadBrokerCertificate(t *testing.T) {
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		wantBody   []byte
		wantErrSub string
	}{
		{
			name: "returns the certificate body",
			handler: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/cert", r.URL.Path)
				_, _ = w.Write([]byte("CERT"))
			},
			wantBody: []byte("CERT"),
		},
		{
			name: "non-2xx response is an error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "nope", http.StatusBadGateway)
			},
			wantErrSub: "502",
		},
		{
			name: "response body is capped at 50 MiB",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(bytes.Repeat([]byte("A"), 51*1024*1024))
			},
			wantBody: bytes.Repeat([]byte("A"), 50*1024*1024),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			t.Cleanup(srv.Close)
			sess, err := newTransport(srv).Connect(context.Background())
			require.NoError(t, err)
			body, err := sess.ReadBrokerCertificate(context.Background())
			if tt.wantErrSub != "" {
				require.ErrorContains(t, err, tt.wantErrSub)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantBody, body)
		})
	}
}

func TestUplinkStashesDownlink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/uplink", r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		assert.Equal(t, []byte("up"), body)
		_, _ = w.Write([]byte("down"))
	}))
	t.Cleanup(srv.Close)

	sess, err := newTransport(srv).Connect(context.Background())
	require.NoError(t, err)
	require.NoError(t, sess.WriteUplink(context.Background(), []byte("up")))
	dl, err := sess.ReadDownlink(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []byte("down"), dl)
}

// TestWriteUplink_SlashVariants_NoDoubleSlash verifies the request path is a
// single clean "/uplink" regardless of a trailing slash on the address or a
// leading slash on the configured path.
func TestWriteUplink_SlashVariants_NoDoubleSlash(t *testing.T) {
	tests := []struct {
		name       string
		addrSuffix string
		uplinkPath string
		statusCode int
	}{
		{name: "no redundant slashes", addrSuffix: "", uplinkPath: "uplink", statusCode: http.StatusOK},
		{name: "trailing slash on address", addrSuffix: "/", uplinkPath: "uplink", statusCode: http.StatusOK},
		{name: "leading slash on path", addrSuffix: "", uplinkPath: "/uplink", statusCode: http.StatusOK},
		{name: "slashes on both", addrSuffix: "/", uplinkPath: "/uplink", statusCode: http.StatusOK},
		{name: "201 status code", addrSuffix: "", uplinkPath: "uplink", statusCode: http.StatusCreated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/uplink", r.URL.Path)
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte("down"))
			}))
			t.Cleanup(srv.Close)

			tr := &pouchhttp.DeviceTransport{
				Client:     srv.Client(),
				Address:    srv.URL + tt.addrSuffix,
				UplinkPath: tt.uplinkPath,
			}
			sess, err := tr.Connect(context.Background())
			require.NoError(t, err)
			require.NoError(t, sess.WriteUplink(context.Background(), []byte("up")))
		})
	}
}

func TestWritePeerInfoNoOp(t *testing.T) {
	sess, err := (&pouchhttp.DeviceTransport{Address: "http://unused"}).Connect(context.Background())
	require.NoError(t, err)
	require.NoError(t, sess.WritePeerInfo(context.Background(), pouch.Info{}))
}

func TestWriteDeviceCertificateNoBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/device", r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		assert.Equal(t, []byte("devcert"), body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	sess, err := newTransport(srv).Connect(context.Background())
	require.NoError(t, err)
	require.NoError(t, sess.WriteDeviceCertificate(context.Background(), []byte("devcert")))
}

func TestContentType(t *testing.T) {
	tests := []struct {
		name string
		call func(pouch.OutgoingSession) error
		want string
	}{
		{
			name: "device certificate POST declares octet-stream",
			call: func(s pouch.OutgoingSession) error {
				return s.WriteDeviceCertificate(context.Background(), []byte("cert"))
			},
			want: "application/octet-stream",
		},
		{
			name: "uplink POST declares octet-stream",
			call: func(s pouch.OutgoingSession) error {
				return s.WriteUplink(context.Background(), []byte("up"))
			},
			want: "application/octet-stream",
		},
		{
			name: "broker certificate GET sends no Content-Type",
			call: func(s pouch.OutgoingSession) error {
				_, err := s.ReadBrokerCertificate(context.Background())
				return err
			},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Get("Content-Type")
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)
			sess, err := newTransport(srv).Connect(context.Background())
			require.NoError(t, err)
			require.NoError(t, tt.call(sess))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	sess, err := newTransport(srv).Connect(context.Background())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = sess.ReadBrokerCertificate(ctx)
	require.Error(t, err)
}
