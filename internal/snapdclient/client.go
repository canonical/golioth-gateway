// Package snapdclient provides a lightweight client for the snapd REST API
// over the Unix socket at /run/snapd.socket. It avoids the heavy
// github.com/snapcore/snapd/client dependency so that connect-agent can build
// as a standalone snap.
package snapdclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const snapdSocket = "/run/snapd.socket"

var (
	defaultClient     *Client
	defaultClientOnce sync.Once
)

// Client communicates with the local snapd daemon over its Unix socket.
type Client struct {
	httpClient *http.Client
}

// Default returns a shared Client instance. The underlying http.Client and
// its Transport are safe for concurrent use, so a single instance is
// sufficient for the entire process.
func Default() *Client {
	defaultClientOnce.Do(func() {
		defaultClient = New()
	})
	return defaultClient
}

// New returns a Client that connects to snapd via its Unix socket.
func New() *Client {
	return &Client{
		httpClient: &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", snapdSocket)
				},
			},
			Timeout: 30 * time.Second,
		},
	}
}

// NewWithHTTPClient returns a Client that uses the provided http.Client.
// This is intended for testing from other packages that need to inject
// fake HTTP responses.
func NewWithHTTPClient(c *http.Client) *Client {
	return &Client{httpClient: c}
}

// snapdResponse is the envelope returned by all /v2/ endpoints.
type snapdResponse struct {
	Type       string          `json:"type"`
	StatusCode int             `json:"status-code"`
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result"`
}

// doGet performs a GET request against snapd and returns the raw Result field.
func (c *Client) doGet(ctx context.Context, path string) (json.RawMessage, error) {
	// The host is ignored for Unix sockets; we use "localhost" by convention.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("cannot create snapd request %s: %w", path, err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("snapd request %s: %w", path, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading snapd response %s: %w", path, err)
	}

	var sr snapdResponse
	if err := json.Unmarshal(body, &sr); err != nil {
		return nil, fmt.Errorf("decoding snapd response %s: %w", path, err)
	}

	if sr.StatusCode < 200 || sr.StatusCode >= 300 {
		return nil, fmt.Errorf("snapd %s returned %s", path, sr.Status)
	}

	return sr.Result, nil
}

// SnapInfo contains the subset of snap information we need.
type SnapInfo struct {
	Name      string        `json:"name"`
	Publisher SnapPublisher `json:"publisher"`
}

// SnapPublisher holds the publisher fields from the store.
type SnapPublisher struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// FindSnap looks up a locally installed snap by name via /v2/snaps/<name>.
// The name is expected to come from the cgroup of a running process, so the
// snap must be installed locally.
func (c *Client) FindSnap(ctx context.Context, name string) (*SnapInfo, error) {
	if name == "" {
		return nil, fmt.Errorf("cannot look up snap: empty name")
	}
	raw, err := c.doGet(ctx, "/v2/snaps/"+url.PathEscape(name))
	if err != nil {
		return nil, err
	}
	var info SnapInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, fmt.Errorf("failed to decode snap info for %q: %w", name, err)
	}
	if info.Name != name {
		return nil, fmt.Errorf("snapd returned snap %q for lookup of %q", info.Name, name)
	}
	return &info, nil
}
