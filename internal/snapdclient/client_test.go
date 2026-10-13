package snapdclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newTestClient(transport roundTripFunc) *Client {
	return &Client{httpClient: &http.Client{Transport: transport}}
}

func snapdEnvelope(t *testing.T, statusCode int, result any) roundTripFunc {
	t.Helper()
	return func(_ *http.Request) (*http.Response, error) {
		resultJSON, _ := json.Marshal(result)
		body := fmt.Sprintf(`{"type":"sync","status-code":%d,"status":"OK","result":%s}`,
			statusCode, string(resultJSON))
		w := httptest.NewRecorder()
		w.WriteHeader(statusCode)
		w.WriteString(body) //nolint:errcheck
		return w.Result(), nil
	}
}

// snapd404 returns a RoundTripper that always replies with a 404 snapd error.
func snapd404() roundTripFunc {
	return func(_ *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		w.WriteHeader(http.StatusNotFound)
		w.WriteString(`{"type":"error","status-code":404,"status":"Not Found","result":null}`) //nolint:errcheck
		return w.Result(), nil
	}
}

// --- New / Default / NewWithHTTPClient ---

func TestNew_returnsNonNilClient(t *testing.T) {
	c := New()
	if c == nil || c.httpClient == nil {
		t.Fatal("New returned nil or missing httpClient")
	}
}

func TestDefault_returnsSameInstance(t *testing.T) {
	a := Default()
	b := Default()
	if a != b {
		t.Fatal("Default() returned different instances")
	}
}

func TestNewWithHTTPClient(t *testing.T) {
	h := &http.Client{}
	c := NewWithHTTPClient(h)
	if c == nil || c.httpClient != h {
		t.Fatal("NewWithHTTPClient mismatch")
	}
}

// --- doGet ---

func TestDoGet(t *testing.T) {
	tests := []struct {
		name    string
		client  *Client
		wantErr bool
	}{
		{"success", newTestClient(snapdEnvelope(t, http.StatusOK,
			SnapInfo{Name: "mysnap"})), false},
		{"non-200", newTestClient(snapd404()), true},
		{"network error", newTestClient(func(_ *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("refused")
		}), true},
		{"malformed JSON", newTestClient(func(_ *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.WriteHeader(http.StatusOK)
			w.WriteString("not json") //nolint:errcheck
			return w.Result(), nil
		}), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.client.doGet(context.Background(), "/v2/snaps/x")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

// --- FindSnap ---

func TestFindSnap_LocalFound_Success(t *testing.T) {
	var gotPath string
	c := newTestClient(func(r *http.Request) (*http.Response, error) {
		gotPath = r.URL.Path
		return snapdEnvelope(t, http.StatusOK,
			SnapInfo{Name: "mysnap", Publisher: SnapPublisher{Username: "pub"}})(r)
	})

	got, err := c.FindSnap(context.Background(), "mysnap")
	require.NoError(t, err)
	assert.Equal(t, "mysnap", got.Name)
	assert.Equal(t, "pub", got.Publisher.Username)
	assert.Equal(t, "/v2/snaps/mysnap", gotPath)
}

func TestFindSnap_LocalLookupFails_NoStoreFallback(t *testing.T) {
	failures := []struct {
		name string
		fn   roundTripFunc
	}{
		{name: "not found", fn: snapd404()},
		{name: "network error", fn: func(_ *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("connection refused")
		}},
		{name: "bad JSON", fn: snapdEnvelope(t, http.StatusOK, "not-an-object")},
		{name: "empty name in response", fn: snapdEnvelope(t, http.StatusOK, SnapInfo{})},
		{name: "mismatched name in response", fn: snapdEnvelope(t, http.StatusOK, SnapInfo{Name: "other"})},
	}
	for _, tc := range failures {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			c := newTestClient(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.RequestURI())
				return tc.fn(r)
			})

			_, err := c.FindSnap(context.Background(), "ghost")
			require.Error(t, err)
			assert.Equal(t, []string{"/v2/snaps/ghost"}, paths, "must not fall back to a store search")
		})
	}
}

func TestFindSnap_EscapesName(t *testing.T) {
	var gotURI string
	c := newTestClient(func(r *http.Request) (*http.Response, error) {
		gotURI = r.URL.EscapedPath()
		return snapd404()(r)
	})

	_, err := c.FindSnap(context.Background(), "../find?name=x")
	require.Error(t, err)
	assert.Equal(t, "/v2/snaps/..%2Ffind%3Fname=x", gotURI)
}

func TestFindSnap_EmptyName_Error(t *testing.T) {
	c := newTestClient(func(_ *http.Request) (*http.Response, error) {
		t.Fatal("unexpected snapd request")
		return nil, nil
	})

	_, err := c.FindSnap(context.Background(), "")
	require.Error(t, err)
}

func TestFindSnap_ContextPropagated(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := newTestClient(func(r *http.Request) (*http.Response, error) {
		return nil, r.Context().Err()
	})

	_, err := c.FindSnap(ctx, "mysnap")
	require.ErrorIs(t, err, context.Canceled)
}
