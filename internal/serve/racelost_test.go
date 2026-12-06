package serve

import (
	"os"
	"path/filepath"
	"testing"
)

// A source that lost a race to an alternate did nothing wrong: when the pass
// ends before the winner's bytes are counted (the winner fails too), only the
// winner is remembered as dead.
func TestRaceLoserIsNotMarkedDeadByExhaust(t *testing.T) {
	s, d := parSetup(t)
	s.mu.Lock()
	p := s.state("peer", track) // sources: peer, alt
	p.sides = []side{{idx: 1, base: 0}}
	p.tried = map[string]bool{"alt": true}
	s.mu.Unlock()
	dir := filepath.Join(d.inc, "alt", "music", "Metallica")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content()[:100], 0o644)

	if !s.sideArrived("peer", track, Source{User: "peer", File: track}) {
		t.Fatal("the alternate's bytes should make it the source in use")
	}
	s.mu.Lock()
	s.exhaust(p, "alt failed") // the winner fails before its bytes are counted: the pass ends
	s.mu.Unlock()
	if s.Dead("peer", track) {
		t.Error("the race loser was marked dead by exhaust")
	}
	if !s.Dead("alt", track) {
		t.Error("the failed winner should be dead")
	}
}
