package serve

import (
	"time"

	"github.com/machetie/slsksource/internal/library"
)

// deadKey is one peer's copy of one file, named as that peer names it. A peer
// that sent nothing for one file is not thereby bad for its other files.
type deadKey struct{ user, remote string }

const (
	// deadFor is how long a peer is believed to be dead for a file; it matches
	// the time Ether remembers a source it refused.
	deadFor = 10 * time.Minute
	// deadCap bounds the memory; the oldest mark goes first.
	deadCap = 2048
)

func keyOf(src Source) deadKey { return deadKey{src.User, src.File.Remote} }

// markDead remembers that src failed to deliver its file. The caller holds mu.
func (s *Server) markDead(src Source) {
	if s.dead == nil {
		s.dead = map[deadKey]time.Time{}
	}
	now := s.clock()
	k := keyOf(src)
	if _, have := s.dead[k]; !have && len(s.dead) >= deadCap {
		var oldest deadKey
		var at time.Time
		first := true
		for kk, t := range s.dead {
			if first || t.Before(at) {
				oldest, at, first = kk, t, false
			}
		}
		delete(s.dead, oldest)
	}
	s.dead[k] = now
}

// isDead is whether src was marked dead less than deadFor ago. The caller holds mu.
func (s *Server) isDead(src Source, now time.Time) bool {
	t, ok := s.dead[keyOf(src)]
	return ok && now.Sub(t) < deadFor
}

// clearDead forgets the mark: src's bytes arrived. The caller holds mu.
func (s *Server) clearDead(src Source) { delete(s.dead, keyOf(src)) }

// Dead is whether user's copy of f is remembered as sending nothing.
func (s *Server) Dead(user string, f library.File) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isDead(Source{User: user, File: f}, s.clock())
}

// allDead is whether every source of the play is dead. The caller holds mu.
func (s *Server) allDead(p *play, now time.Time) bool {
	for _, src := range p.sources {
		if !s.isDead(src, now) {
			return false
		}
	}
	return true
}
