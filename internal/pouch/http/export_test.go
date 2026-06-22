package http

import "time"

// SetNow overrides the CertSource clock for deterministic tests.
func (s *CertSource) SetNow(f func() time.Time) { s.now = f }

// SetRetryDelay overrides the Init backoff base delay for fast tests.
func (s *CertSource) SetRetryDelay(d time.Duration) { s.retryDelay = d }
