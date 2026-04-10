package snapdclient

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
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

// sequentialTransport returns a RoundTripper that cycles through the given
// handlers in order. Calls beyond the last handler reuse the last one.
func sequentialTransport(handlers ...roundTripFunc) roundTripFunc {
	i := 0
	return func(r *http.Request) (*http.Response, error) {
		h := handlers[i]
		if i < len(handlers)-1 {
			i++
		}
		return h(r)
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
			_, err := tt.client.doGet("/v2/snaps/x")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

// --- FindSnap ---

func TestFindSnap(t *testing.T) {
	t.Run("local found", func(t *testing.T) {
		c := newTestClient(snapdEnvelope(t, http.StatusOK,
			SnapInfo{Name: "mysnap", Publisher: SnapPublisher{Username: "pub"}}))
		got, err := c.FindSnap("mysnap")
		if err != nil || got.Name != "mysnap" {
			t.Fatalf("got %+v, err %v", got, err)
		}
	})

	t.Run("fallback to store", func(t *testing.T) {
		store := []SnapInfo{{Name: "store-snap", Publisher: SnapPublisher{Username: "sp"}}}
		storeBody, _ := json.Marshal(store)
		c := newTestClient(sequentialTransport(
			snapd404(),
			func(_ *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				w.WriteHeader(http.StatusOK)
				_, _ = fmt.Fprintf(w, `{"type":"sync","status-code":200,"status":"OK","result":%s}`, storeBody)
				return w.Result(), nil
			},
		))
		got, err := c.FindSnap("store-snap")
		if err != nil || got.Name != "store-snap" {
			t.Fatalf("got %+v, err %v", got, err)
		}
	})

	notFoundTests := []struct {
		name string
		fn   roundTripFunc
	}{
		{"not found anywhere", snapd404()},
		{"store returns empty list", sequentialTransport(
			snapd404(),
			snapdEnvelope(t, http.StatusOK, []SnapInfo{}),
		)},
		{"local bad JSON", sequentialTransport(
			snapdEnvelope(t, http.StatusOK, "not-an-object"),
			snapd404(),
		)},
		{"store bad JSON results", sequentialTransport(
			snapd404(),
			snapdEnvelope(t, http.StatusOK, "not-an-array"),
		)},
	}
	for _, tt := range notFoundTests {
		t.Run(tt.name, func(t *testing.T) {
			c := newTestClient(tt.fn)
			if _, err := c.FindSnap("ghost"); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

// --- KnownAssertions ---

func TestKnownAssertions(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		c := newTestClient(func(_ *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.WriteHeader(http.StatusOK)
			w.WriteString("type: account\naccount-id: abc123\nusername: testuser\n") //nolint:errcheck
			return w.Result(), nil
		})
		got, err := c.KnownAssertions("account", map[string]string{"username": "testuser"})
		if err != nil || len(got) == 0 || got[0].Headers["account-id"] != "abc123" {
			t.Fatalf("got %+v, err %v", got, err)
		}
	})

	t.Run("network error", func(t *testing.T) {
		c := newTestClient(func(_ *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("refused")
		})
		if _, err := c.KnownAssertions("account", nil); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("nil headers sends no query params", func(t *testing.T) {
		c := newTestClient(func(r *http.Request) (*http.Response, error) {
			if r.URL.RawQuery != "" {
				t.Fatalf("expected no query params, got %q", r.URL.RawQuery)
			}
			w := httptest.NewRecorder()
			w.WriteHeader(http.StatusOK)
			return w.Result(), nil
		})
		got, err := c.KnownAssertions("account", nil)
		if err != nil || len(got) != 0 {
			t.Fatalf("got %+v, err %v", got, err)
		}
	})
}
