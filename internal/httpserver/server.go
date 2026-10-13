// Package httpserver exposes a loopback HTTP endpoint that lets non-MQTT snaps
// issue synchronous request/response calls. Each request is mapped to the
// global MQTT namespace and bridged through the agent's shared remote broker
// connection to an HTTP_PROXY connector, whose response is returned to the
// caller.
//
// Authorization is delegated entirely to EMQX/TMS/OpenFGA: this path performs
// no local ACL checks. Snap identity is established from the kernel-attributed
// owner of the TCP connection and fails closed.
package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/canonical/connect-agent/internal/config"
	"github.com/canonical/connect-agent/internal/hooks"
)

// Bridge is the consumer-side view of the MQTT hook needed by the HTTP server.
// It is implemented by *hooks.Hook.
type Bridge interface {
	// AccountNamespace returns the top-level topic namespace segment.
	AccountNamespace() string
	// DeviceID returns the composite device identifier.
	DeviceID() string
	// Request publishes the request envelope to the global topic for
	// (publisher, service) and blocks for the correlated response envelope.
	Request(ctx context.Context, publisher, service string, payload []byte) ([]byte, error)
}

// requestEnvelope is the wire format sent to the HTTP_PROXY connector. The JSON
// tags must match the connector's contract. Body is a []byte so the JSON
// encoder base64-encodes it, letting arbitrary binary payloads (e.g. Landscape
// bpickle) survive JSON transport.
type requestEnvelope struct {
	Scheme  string              `json:"scheme"`
	Method  string              `json:"method"`
	Path    string              `json:"path"`
	Body    []byte              `json:"body"`
	Headers map[string][]string `json:"headers"`
}

// responseEnvelope is the wire format returned by the HTTP_PROXY connector.
// Body is a []byte (see requestEnvelope).
type responseEnvelope struct {
	StatusCode int                 `json:"status-code"`
	Headers    map[string][]string `json:"headers"`
	Body       []byte              `json:"body"`
}

// Server is the loopback HTTP endpoint that bridges HTTP to MQTT.
type Server struct {
	log        *slog.Logger
	bridge     Bridge
	identifier *snapIdentifier
	timeout    time.Duration
	httpSrv    *http.Server
}

// New constructs an HTTP server bound to loopback on cfg.HTTPPort. Call Serve
// to start listening.
func New(cfg config.Config, logger *slog.Logger, bridge Bridge) *Server {
	s := &Server{
		log:        logger,
		bridge:     bridge,
		identifier: newSnapIdentifier(),
		timeout:    cfg.HTTPRequestTimeout,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handle)

	s.httpSrv = &http.Server{
		Addr:              net.JoinHostPort("127.0.0.1", fmt.Sprintf("%d", cfg.HTTPPort)),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// Serve starts listening for HTTP requests. It blocks until the server is
// closed; callers typically run it in a goroutine.
func (s *Server) Serve() error {
	s.log.Info("HTTP endpoint listening",
		"addr", s.httpSrv.Addr,
		"device_id", s.bridge.DeviceID())
	if err := s.httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Close gracefully shuts the HTTP server down.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.httpSrv.Shutdown(ctx)
}

// handle bridges a single HTTP request to MQTT and writes the proxied response.
func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	publisher, err := s.identifier.identify(r.Context(), r.RemoteAddr)
	if err != nil {
		s.log.Warn("rejecting HTTP request: could not identify caller",
			"remote_addr", r.RemoteAddr, "error", err)
		http.Error(w, "could not identify calling process", http.StatusForbidden)
		return
	}

	service, path := splitServicePath(r.URL.Path)
	if service == "" {
		http.Error(w, "request path must start with a service segment", http.StatusBadRequest)
		return
	}
	// Preserve the query string: the connector reconstructs the upstream URL
	// by concatenating endpoint + path, so the raw query must ride along here
	if r.URL.RawQuery != "" {
		path += "?" + r.URL.RawQuery
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "could not read request body", http.StatusBadRequest)
		return
	}

	env := requestEnvelope{
		Scheme:  "https",
		Method:  r.Method,
		Path:    path,
		Body:    body,
		Headers: r.Header,
	}
	payload, err := json.Marshal(env)
	if err != nil {
		http.Error(w, "could not encode request", http.StatusInternalServerError)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()

	respPayload, err := s.bridge.Request(ctx, publisher, service, payload)
	if err != nil {
		s.writeBridgeError(w, ctx, err, publisher, service)
		return
	}

	var resp responseEnvelope
	if err := json.Unmarshal(respPayload, &resp); err != nil {
		s.log.Error("could not decode connector response", "error", err)
		http.Error(w, "invalid response from connector", http.StatusBadGateway)
		return
	}

	for key, values := range resp.Headers {
		for _, v := range values {
			w.Header().Add(key, v)
		}
	}
	status := resp.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(resp.Body)
}

// writeBridgeError maps a bridge error to an appropriate HTTP status.
func (s *Server) writeBridgeError(w http.ResponseWriter, ctx context.Context, err error, publisher, service string) {
	switch {
	case errors.Is(err, hooks.ErrBridgeNotReady):
		s.log.Warn("HTTP request rejected: bridge not ready",
			"publisher", publisher, "service", service)
		http.Error(w, "remote broker connection not ready", http.StatusServiceUnavailable)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		s.log.Warn("HTTP request timed out waiting for response",
			"publisher", publisher, "service", service)
		http.Error(w, "timed out waiting for response", http.StatusGatewayTimeout)
	default:
		s.log.Error("HTTP request failed",
			"publisher", publisher, "service", service, "error", err)
		http.Error(w, "request failed", http.StatusBadGateway)
	}
}

// splitServicePath separates the first path segment (the service, used as the
// local MQTT topic) from the remaining path forwarded to the connector.
//
//	"/httpbin/anything/x" -> service "httpbin", path "/anything/x"
//	"/httpbin"            -> service "httpbin", path ""
func splitServicePath(urlPath string) (service, path string) {
	trimmed := strings.TrimPrefix(urlPath, "/")
	if trimmed == "" {
		return "", ""
	}
	if i := strings.IndexByte(trimmed, '/'); i >= 0 {
		return trimmed[:i], trimmed[i:]
	}
	return trimmed, ""
}
