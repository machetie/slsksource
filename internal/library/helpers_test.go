package library

import (
	"time"

	"github.com/machetie/slsksource/internal/slskd"
)

// Group builds releases the way the tests spell it: Build with the options.
func Group(responses []slskd.Response, losslessOnly bool, limit int, now time.Time) []Release {
	return Build(responses, Options{LosslessOnly: losslessOnly, Limit: limit, Now: now})
}

func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byID)
}
