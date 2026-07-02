package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/canonical/connect-agent/internal/hooks"
)

var discardLog = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestSplitServicePath(t *testing.T) {
	testCases := []struct {
		name            string
		urlPath         string
		expectedService string
		expectedPath    string
	}{
		{
			name:            "service with nested path",
			urlPath:         "/httpbin/anything/x",
			expectedService: "httpbin",
			expectedPath:    "/anything/x",
		},
		{
			name:            "service only",
			urlPath:         "/httpbin",
			expectedService: "httpbin",
			expectedPath:    "",
		},
		{
			name:            "service with trailing slash",
			urlPath:         "/httpbin/",
			expectedService: "httpbin",
			expectedPath:    "/",
		},
		{
			name:            "empty path",
			urlPath:         "/",
			expectedService: "",
			expectedPath:    "",
		},
		{
			name:            "no leading slash",
			urlPath:         "",
			expectedService: "",
			expectedPath:    "",
		},
		{
			name:            "single segment without leading slash",
			urlPath:         "httpbin/anything",
			expectedService: "httpbin",
			expectedPath:    "/anything",
		},
		{
			name:            "deeply nested path preserved",
			urlPath:         "/svc/a/b/c/d",
			expectedService: "svc",
			expectedPath:    "/a/b/c/d",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			service, path := splitServicePath(tc.urlPath)
			assert.Equal(t, tc.expectedService, service)
			assert.Equal(t, tc.expectedPath, path)
		})
	}
}

func TestWriteBridgeError(t *testing.T) {
	// expiredCtx returns a context whose Err() reports DeadlineExceeded.
	expiredCtx := func(t *testing.T) context.Context {
		t.Helper()
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Hour))
		t.Cleanup(cancel)
		return ctx
	}

	testCases := []struct {
		name           string
		ctx            func(*testing.T) context.Context
		err            error
		expectedStatus int
	}{
		{
			name:           "bridge not ready maps to service unavailable",
			ctx:            func(*testing.T) context.Context { return context.Background() },
			err:            hooks.ErrBridgeNotReady,
			expectedStatus: http.StatusServiceUnavailable,
		},
		{
			name:           "wrapped bridge not ready maps to service unavailable",
			ctx:            func(*testing.T) context.Context { return context.Background() },
			err:            errors.Join(errors.New("outer"), hooks.ErrBridgeNotReady),
			expectedStatus: http.StatusServiceUnavailable,
		},
		{
			name:           "deadline exceeded maps to gateway timeout",
			ctx:            expiredCtx,
			err:            context.DeadlineExceeded,
			expectedStatus: http.StatusGatewayTimeout,
		},
		{
			name:           "generic error maps to bad gateway",
			ctx:            func(*testing.T) context.Context { return context.Background() },
			err:            errors.New("something broke"),
			expectedStatus: http.StatusBadGateway,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{log: discardLog}
			rec := httptest.NewRecorder()

			s.writeBridgeError(rec, tc.ctx(t), tc.err, "canonical", "httpbin")

			assert.Equal(t, tc.expectedStatus, rec.Code)
		})
	}
}

// TestWriteBridgeError_NotReadyTakesPrecedence verifies that a not-ready error
// is reported as such even when the context has also expired, matching the
// switch ordering in writeBridgeError.
func TestWriteBridgeError_NotReadyTakesPrecedence(t *testing.T) {
	s := &Server{log: discardLog}
	rec := httptest.NewRecorder()

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Hour))
	defer cancel()

	s.writeBridgeError(rec, ctx, hooks.ErrBridgeNotReady, "canonical", "httpbin")

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestResponseEnvelope_DecodeRoundTrip(t *testing.T) {
	// Binary body must survive JSON transport via base64 encoding.
	binaryBody := []byte{0x00, 0x01, 0x02, 0xff, 0xfe}
	original := responseEnvelope{
		StatusCode: http.StatusCreated,
		Headers: map[string][]string{
			"Content-Type":    {"application/octet-stream"},
			"X-Custom-Header": {"a", "b"},
		},
		Body: binaryBody,
	}

	payload, err := json.Marshal(original)
	require.NoError(t, err)

	var decoded responseEnvelope
	require.NoError(t, json.Unmarshal(payload, &decoded))

	assert.Equal(t, original.StatusCode, decoded.StatusCode)
	assert.Equal(t, original.Headers, decoded.Headers)
	assert.Equal(t, binaryBody, decoded.Body)
}

func TestResponseEnvelope_DecodeInvalidPayload(t *testing.T) {
	var resp responseEnvelope
	err := json.Unmarshal([]byte("not-json"), &resp)
	assert.Error(t, err)
}

func TestRequestEnvelope_EncodeBinaryBody(t *testing.T) {
	// Arbitrary binary payloads (e.g. Landscape bpickle) must round-trip.
	binaryBody := []byte{0xde, 0xad, 0xbe, 0xef}
	env := requestEnvelope{
		Scheme:  "https",
		Method:  http.MethodPost,
		Path:    "/anything?q=1",
		Body:    binaryBody,
		Headers: map[string][]string{"Content-Type": {"application/octet-stream"}},
	}

	payload, err := json.Marshal(env)
	require.NoError(t, err)

	var decoded requestEnvelope
	require.NoError(t, json.Unmarshal(payload, &decoded))

	assert.Equal(t, env.Scheme, decoded.Scheme)
	assert.Equal(t, env.Method, decoded.Method)
	assert.Equal(t, env.Path, decoded.Path)
	assert.Equal(t, binaryBody, decoded.Body)
	assert.Equal(t, env.Headers, decoded.Headers)
}
