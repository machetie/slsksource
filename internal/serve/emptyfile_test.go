package serve

import (
	"os"
	"path/filepath"
	"testing"
)

// A file that exists but is empty (created before it is filled) is never a
// finished download, whatever size is expected or unknown.
func TestEmptyFileIsNotComplete(t *testing.T) {
	s, _, down, _ := setup(t)
	dir := filepath.Join(down, "Metallica")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`)
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Complete("peer", track); ok {
		t.Fatal("a 0-byte file counted as finished")
	}
	// The same through the cached path.
	s.fmu.Lock()
	if s.found == nil {
		s.found = map[string]string{}
	}
	s.found["peer\x00"+track.Remote] = p
	s.fmu.Unlock()
	if _, ok := s.Complete("peer", track); ok {
		t.Fatal("a 0-byte file counted as finished through the cached path")
	}
	// An announced size of 0 does not make an empty file finished either.
	z := track
	z.Size = 0
	if _, ok := s.Complete("peer", z); ok {
		t.Fatal("an empty file counted as finished for an unknown size")
	}
}
