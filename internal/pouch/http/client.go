// Package http implements a pouch.DeviceTransport over HTTP.
//
// Each protocol verb maps to a single HTTP call against an upstream broker:
//
//	WritePeerInfo            no-op
//	ReadBrokerCertificate    GET  <Address>/<BrokerCertPath>
//	WriteDeviceCertificate   POST <Address>/<DeviceCertPath>
//	WriteUplink              POST <Address>/<UplinkPath>; response body
//	                         is the downlink, stashed for ReadDownlink
//	ReadDownlink             returns the body stashed by WriteUplink
//
// The existing upstream API does not consume peer-info, so the SNR
// optimization available on BLE is unavailable here; ReadBrokerCertificate
// always issues a GET and the upstream always responds with the cert.
package http

import (
	"bytes"
	"context"
	"fmt"
	"io"
	nethttp "net/http"
	neturl "net/url"
	"time"

	"github.com/canonical/golioth-gateway/internal/pouch"
)

// maxResponseBytes caps HTTP response bodies to prevent unbounded
// allocation from a misbehaving upstream.
const maxResponseBytes = 50 * 1024 * 1024 // 50MiB

// DeviceTransport opens pouch.OutgoingSessions to an upstream broker over
// HTTP.
type DeviceTransport struct {
	// Client is the HTTP client used for all requests. If nil, a default
	// with a 30-second timeout is used.
	Client *nethttp.Client

	// Address is the upstream broker's base URL, e.g.
	// "https://upstream.example.com".
	Address string

	// BrokerCertPath is the path under Address that returns the upstream
	// broker's current certificate via GET.
	BrokerCertPath string

	// DeviceCertPath is the path under Address that accepts a device
	// certificate via POST.
	DeviceCertPath string

	// UplinkPath is the path under Address that accepts an uplink payload
	// via POST and returns the downlink in the response body.
	UplinkPath string
}

// Connect returns a new OutgoingSession bound to this transport. It performs no
// I/O; each session method issues its own HTTP request.
func (t *DeviceTransport) Connect(ctx context.Context) (pouch.OutgoingSession, error) {
	client := t.Client
	if client == nil {
		client = &nethttp.Client{Timeout: 30 * time.Second}
	}
	return &outgoingSession{transport: t, client: client}, nil
}

type outgoingSession struct {
	transport *DeviceTransport
	client    *nethttp.Client
	downlink  []byte
}

func (s *outgoingSession) WritePeerInfo(ctx context.Context, info pouch.Info) error {
	return nil
}

func (s *outgoingSession) ReadBrokerCertificate(ctx context.Context) ([]byte, error) {
	return s.do(ctx, nethttp.MethodGet, s.transport.BrokerCertPath, nil, true)
}

func (s *outgoingSession) WriteDeviceCertificate(ctx context.Context, cert []byte) error {
	_, err := s.do(ctx, nethttp.MethodPost, s.transport.DeviceCertPath, cert, false)
	return err
}

func (s *outgoingSession) WriteUplink(ctx context.Context, payload []byte) error {
	body, err := s.do(ctx, nethttp.MethodPost, s.transport.UplinkPath, payload, true)
	if err != nil {
		return err
	}
	s.downlink = body
	return nil
}

func (s *outgoingSession) ReadDownlink(ctx context.Context) ([]byte, error) {
	return s.downlink, nil
}

func (s *outgoingSession) Close() error {
	return nil
}

func (s *outgoingSession) do(ctx context.Context, method, path string, body []byte, readBody bool) ([]byte, error) {
	url, err := neturl.JoinPath(s.transport.Address, path) // #nosec G125 -- path is internal endpoint configuration
	if err != nil {
		return nil, fmt.Errorf("%s %s: build url: %w", method, path, err)
	}
	var reqBody io.Reader
	if body != nil {
		reqBody = bytes.NewReader(body)
	}
	req, err := nethttp.NewRequestWithContext(ctx, method, url, reqBody)
	if err != nil {
		return nil, fmt.Errorf("%s %s: create request: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < nethttp.StatusOK || resp.StatusCode >= nethttp.StatusMultipleChoices {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, b)
	}
	if !readBody {
		return nil, nil
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
}
