package http

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	nethttp "net/http"
	neturl "net/url"
	"sync"
	"time"
)

// CertSource fetches the upstream broker's certificate over HTTP and
// caches it in memory. It implements pouch.BrokerCertificateSource.
//
// The cache is refreshed lazily: Certificate re-fetches when the cached
// value is older than cacheTTL. On fetch failure the previous cert is
// served and a warning is logged.
//
// Init pre-warms the cache at startup with exponential backoff so the
// first session doesn't pay a network round-trip.
type CertSource struct {
	client     *nethttp.Client
	address    string
	path       string
	logger     *slog.Logger
	cacheTTL   time.Duration
	retryDelay time.Duration
	now        func() time.Time

	mu        sync.Mutex
	cert      []byte
	fetchedAt time.Time
}

// CertSourceOption configures a CertSource.
type CertSourceOption func(*CertSource)

// WithHTTPClient sets the HTTP client used to fetch the certificate.
func WithHTTPClient(c *nethttp.Client) CertSourceOption {
	return func(s *CertSource) { s.client = c }
}

// WithLogger sets the CertSource's logger.
func WithLogger(l *slog.Logger) CertSourceOption {
	return func(s *CertSource) { s.logger = l }
}

// WithCacheTTL sets how long a fetched certificate is served before refreshing.
func WithCacheTTL(d time.Duration) CertSourceOption {
	return func(s *CertSource) { s.cacheTTL = d }
}

// NewCertSource creates a CertSource that fetches the broker certificate from
// path under address.
func NewCertSource(address, path string, opts ...CertSourceOption) *CertSource {
	s := &CertSource{
		address:    address,
		path:       path,
		client:     &nethttp.Client{Timeout: 10 * time.Second},
		logger:     slog.Default(),
		cacheTTL:   24 * time.Hour,
		retryDelay: time.Second,
		now:        time.Now,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Certificate returns the cached cert, refreshing it synchronously if
// the cache is empty or older than cacheTTL. On refresh failure the
// previous cert is returned and the failure is logged.
func (s *CertSource) Certificate(ctx context.Context) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cert != nil && s.now().Sub(s.fetchedAt) < s.cacheTTL {
		return s.cert, nil
	}
	cert, err := s.fetch(ctx)
	if err != nil {
		if s.cert != nil {
			s.logger.Warn("cert refresh failed, serving cached", "error", err)
			return s.cert, nil
		}
		return nil, err
	}
	s.cert = cert
	s.fetchedAt = s.now()
	return s.cert, nil
}

// Init fetches the cert with exponential backoff until success or ctx is
// cancelled.
func (s *CertSource) Init(ctx context.Context) error {
	delay := s.retryDelay
	const maxDelay = 60 * time.Second
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		cert, err := s.fetch(ctx)
		if err == nil && cert != nil {
			s.mu.Lock()
			s.cert = cert
			s.fetchedAt = s.now()
			s.mu.Unlock()
			return nil
		}
		s.logger.Warn("cert fetch failed, retrying", "error", err, "delay", delay)
		timer.Reset(delay)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
		}
	}
}

func (s *CertSource) fetch(ctx context.Context) ([]byte, error) {
	url, err := neturl.JoinPath(s.address, s.path) // #nosec G125 -- path is internal endpoint configuration
	if err != nil {
		return nil, fmt.Errorf("build url: %w", err)
	}
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != nethttp.StatusOK {
		return nil, fmt.Errorf("status %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
}
