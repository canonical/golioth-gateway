// Package snapdclient provides a lightweight client for the snapd REST API
// over the Unix socket at /run/snapd.socket. It avoids the heavy
// github.com/snapcore/snapd/client dependency so that telemagent can build
// as a standalone snap.
package snapdclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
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

// snapdResponse is the envelope returned by all /v2/ endpoints.
type snapdResponse struct {
	Type       string          `json:"type"`
	StatusCode int             `json:"status-code"`
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result"`
}

// doGet performs a GET request against snapd and returns the raw Result field.
func (c *Client) doGet(path string) (json.RawMessage, error) {
	// The host is ignored for Unix sockets; we use "localhost" by convention.
	resp, err := c.httpClient.Get("http://localhost" + path)
	if err != nil {
		return nil, fmt.Errorf("snapd request %s: %w", path, err)
	}
	defer resp.Body.Close()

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

// FindSnap looks up a snap by name. It first queries the local snapd daemon
// for installed snap info (/v2/snaps/<name>), falling back to the store
// search (/v2/find?name=<name>) when the snap is not installed locally.
func (c *Client) FindSnap(name string) (*SnapInfo, error) {
	// Try local installed snap first.
	raw, err := c.doGet("/v2/snaps/" + name)
	if err == nil {
		var info SnapInfo
		if err := json.Unmarshal(raw, &info); err == nil && info.Name != "" {
			return &info, nil
		}
	}

	// Fall back to store search.
	raw, err = c.doGet("/v2/find?name=" + name)
	if err != nil {
		return nil, fmt.Errorf("snap %q not found locally or in store: %w", name, err)
	}

	var results []SnapInfo
	if err := json.Unmarshal(raw, &results); err != nil {
		return nil, fmt.Errorf("decoding snap find results: %w", err)
	}

	if len(results) == 0 {
		return nil, fmt.Errorf("snap %q not found", name)
	}

	return &results[0], nil
}

// Assertion is a parsed snap assertion with string headers.
type Assertion struct {
	Headers map[string]string
}

// KnownAssertions queries snapd for assertions of the given type,
// optionally filtered by the provided header key-value pairs.
func (c *Client) KnownAssertions(assertionType string, headers map[string]string) ([]Assertion, error) {
	qp := url.Values{}
	for k, v := range headers {
		qp.Set(k, v)
	}

	reqPath := "/v2/assertions/" + assertionType
	if encoded := qp.Encode(); encoded != "" {
		reqPath += "?" + encoded
	}

	// The assertions endpoint returns raw text, not JSON.
	resp, err := c.httpClient.Get("http://localhost" + reqPath)
	if err != nil {
		return nil, fmt.Errorf("snapd assertions request %s: %w", reqPath, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading assertions response: %w", err)
	}

	return parseAssertionStream(body), nil
}

const (
	// retryBaseDelay is the base delay between serial assertion retries.
	retryBaseDelay = 500 * time.Millisecond
	// maxRetries is the number of attempts for serial assertion queries.
	maxRetries = 5
)

// fetchSerialAssertions queries the snapd API for serial assertions with
// exponential back-off retries.
func fetchSerialAssertions() ([]Assertion, error) {
	client := Default()

	var assertions []Assertion
	var err error
	for i := range maxRetries {
		assertions, err = client.KnownAssertions("serial", nil)
		if err == nil && len(assertions) > 0 {
			return assertions, nil
		}
		time.Sleep(retryBaseDelay * time.Duration(math.Pow(2, float64(i))))
	}

	if err != nil {
		return nil, fmt.Errorf("could not fetch serial assertions after %d retries: %w", maxRetries, err)
	}
	return nil, fmt.Errorf("could not get serial assertions after %d retries", maxRetries)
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
