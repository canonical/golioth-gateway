package http_test

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	pouchhttp "github.com/canonical/golioth-gateway/internal/pouch/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCertSourceCertificate exercises the lazy cache as a scripted sequence of
// Certificate calls against one server with a controllable clock and failure
// switch: a TTL cache hit, refetch after expiry, stale-on-failure, and the
// empty-cache failure.
func TestCertSourceCertificate(t *testing.T) {
	const body = "CERT"
	// step is one Certificate call: optionally advance the clock and/or flip
	// the server to failing first, then assert the outcome.
	type step struct {
		advance  time.Duration // clock advance before the call
		failFrom bool          // from this call on, the server returns 500
		wantErr  bool
		wantHits int32 // cumulative server hits expected after the call
	}
	tests := []struct {
		name  string
		ttl   time.Duration
		steps []step
	}{
		{
			name: "second call within TTL is served from cache",
			ttl:  time.Hour,
			steps: []step{
				{wantHits: 1},
				{wantHits: 1},
			},
		},
		{
			name: "call after TTL refetches",
			ttl:  time.Minute,
			steps: []step{
				{wantHits: 1},
				{advance: 2 * time.Minute, wantHits: 2},
			},
		},
		{
			name: "stale cert is served when refetch fails",
			ttl:  time.Minute,
			steps: []step{
				{wantHits: 1},
				{advance: 2 * time.Minute, failFrom: true, wantHits: 2}, // no error
			},
		},
		{
			name: "error when first fetch fails with empty cache",
			ttl:  time.Minute,
			steps: []step{
				{failFrom: true, wantErr: true, wantHits: 1},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits int32
			var fail atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&hits, 1)
				if fail.Load() {
					http.Error(w, "down", http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte(body))
			}))
			t.Cleanup(srv.Close)

			now := time.Unix(1000, 0)
			cs := pouchhttp.NewCertSource(srv.URL, "cert",
				pouchhttp.WithHTTPClient(srv.Client()),
				pouchhttp.WithCacheTTL(tt.ttl),
				pouchhttp.WithLogger(slog.New(slog.DiscardHandler)))
			cs.SetNow(func() time.Time { return now })

			for i, s := range tt.steps {
				now = now.Add(s.advance)
				if s.failFrom {
					fail.Store(true)
				}
				cert, err := cs.Certificate(context.Background())
				if s.wantErr {
					require.Error(t, err, "step %d", i)
				} else {
					require.NoError(t, err, "step %d", i)
					assert.Equal(t, []byte(body), cert, "step %d cert", i)
				}
				assert.Equal(t, s.wantHits, atomic.LoadInt32(&hits), "step %d hits", i)
			}
		})
	}
}

// TestCertSourceCertificate_SlashVariants_NoDoubleSlash verifies the fetch URL
// is a single clean "/cert" regardless of a trailing slash on the address or a
// leading slash on the configured path.
func TestCertSourceCertificate_SlashVariants_NoDoubleSlash(t *testing.T) {
	tests := []struct {
		name       string
		addrSuffix string
		certPath   string
	}{
		{name: "no redundant slashes", addrSuffix: "", certPath: "cert"},
		{name: "trailing slash on address", addrSuffix: "/", certPath: "cert"},
		{name: "leading slash on path", addrSuffix: "", certPath: "/cert"},
		{name: "slashes on both", addrSuffix: "/", certPath: "/cert"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/cert", r.URL.Path)
				_, _ = w.Write([]byte("CERT"))
			}))
			t.Cleanup(srv.Close)

			cs := pouchhttp.NewCertSource(srv.URL+tt.addrSuffix, tt.certPath,
				pouchhttp.WithHTTPClient(srv.Client()),
				pouchhttp.WithLogger(slog.New(slog.DiscardHandler)))
			_, err := cs.Certificate(context.Background())
			require.NoError(t, err)
		})
	}
}

// TestCertSourceInit covers Init across three paths: immediate success,
// retry-then-succeed (the backoff timer fires and the loop continues), and
// ctx cancellation aborting the wait. The backoff base delay is shrunk so the
// retry cases don't wait real seconds.
func TestCertSourceInit(t *testing.T) {
	tests := []struct {
		name      string
		failTimes int   // 500s served before the cert
		cancelCtx bool  // run Init with an already-cancelled context
		wantErr   error // expected Init error (nil = success)
		wantHits  int32 // server hits expected
	}{
		{name: "succeeds on the first attempt", wantHits: 1},
		{name: "succeeds on the second attempt", failTimes: 1, wantHits: 2},
		{name: "succeeds after several retries", failTimes: 3, wantHits: 4},
		{name: "context cancellation aborts the retry loop", cancelCtx: true, wantErr: context.Canceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if atomic.AddInt32(&hits, 1) <= int32(tt.failTimes) {
					http.Error(w, "down", http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte("CERT"))
			}))
			t.Cleanup(srv.Close)

			cs := pouchhttp.NewCertSource(srv.URL, "cert",
				pouchhttp.WithHTTPClient(srv.Client()),
				pouchhttp.WithLogger(slog.New(slog.DiscardHandler)))
			cs.SetRetryDelay(time.Millisecond)

			ctx := context.Background()
			if tt.cancelCtx {
				// A cancelled context makes the wait return via the ctx.Done
				// branch; a long delay keeps the timer from racing it.
				cs.SetRetryDelay(time.Hour)
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}

			err := cs.Init(ctx)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.Equal(t, tt.wantHits, atomic.LoadInt32(&hits))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantHits, atomic.LoadInt32(&hits))

			// Init warmed the cache: Certificate does not hit the server again.
			_, err = cs.Certificate(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tt.wantHits, atomic.LoadInt32(&hits))
		})
	}
}
