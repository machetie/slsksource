package serve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/machetie/slsksource/internal/slskd"
)

// Two users may share the same remote path with different sizes: a size learned
// for one must not be taken for the other's.
func TestLearnedSizeAndFoundPathAreKeyedByUser(t *testing.T) {
	s, _, down, _ := setup(t)
	f := track
	realA := f.Size + 5000
	s.learnSize("alice", f, slskd.Transfer{Size: realA})
	if got := s.realSize("alice", f); got != realA {
		t.Fatalf("alice real size %d, want %d", got, realA)
	}
	if got := s.realSize("bob", f); got != 0 {
		t.Fatalf("bob got alice's learned size %d", got)
	}
	// alice's real-size file is on disk: bob (announced size f.Size) must not get it.
	writeFinished(t, down, int(realA))
	if p, ok := s.Complete("alice", f); !ok || p == "" {
		t.Fatal("alice's file not found")
	}
	if p, ok := s.Complete("bob", f); ok {
		t.Fatalf("bob was given alice's file %s", p)
	}
	// bob's own size, learned later, matches only bob's file.
	realB := f.Size + 77
	s.learnSize("bob", f, slskd.Transfer{Size: realB})
	if _, ok := s.Complete("bob", f); ok {
		t.Fatal("bob matched a file of alice's size")
	}
	if s.realSize("alice", f) != realA || s.realSize("bob", f) != realB {
		t.Fatal("sizes crossed")
	}
}

// A symlink swapped in for the cached finished file is not served.
func TestCachedFinishedPathIsNotASymlinkFollowed(t *testing.T) {
	s, _, down, _ := setup(t)
	all := writeFinished(t, down, int(track.Size))
	p, ok := s.Complete("peer", track)
	if !ok {
		t.Fatal("not found")
	}
	outside := filepath.Join(t.TempDir(), "secret.flac")
	if err := os.WriteFile(outside, all, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p)
	if err := os.Symlink(outside, p); err != nil {
		t.Skip("no symlinks")
	}
	if got, ok := s.Complete("peer", track); ok {
		t.Fatalf("a symlink was served from the cache: %s", got)
	}
}
