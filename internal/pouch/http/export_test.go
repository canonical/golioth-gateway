package http

import "time"

// SetNow overrides the CertSource clock for deterministic tests.
func (s *CertSource) SetNow(f func() time.Time) { s.now = f }
