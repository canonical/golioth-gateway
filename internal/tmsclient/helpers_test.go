package tmsclient_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/canonical/connect-agent/internal/tmsclient"
)

// tmsStatusServer returns an httptest server that replies with the given
// status code and body. The server is closed when the test ends.
func tmsStatusServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// newTMS creates a tmsclient.Client targeting the given URL with default options.
func newTMS(t *testing.T, url string) *tmsclient.Client {
	t.Helper()
	c, err := tmsclient.New(url, tmsclient.Options{})
	if err != nil {
		t.Fatalf("tmsclient.New: %v", err)
	}
	return c
}
