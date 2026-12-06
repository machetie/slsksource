package serve

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Readers poll every 200 ms: the downloads folder is not scanned each time.
func TestTheDownloadsFolderIsNotRescannedOnEveryPoll(t *testing.T) {
	s, _, down, inc := setup(t)
	dir := filepath.Join(inc, "peer", "music", "Metallica")
	_ = os.MkdirAll(dir, 0o755)
	part := filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`)
	_ = os.WriteFile(part, content()[:1000], 0o644)
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(down, old, old) // a folder that has been quiet for a while
	for i := 0; i < 100; i++ {
		if _, ok := s.finished("peer", track); ok {
			t.Fatal("not finished yet")
		}
	}
	if n := s.scans.Load(); n > 3 {
		t.Errorf("%d scans of the downloads folder for 100 polls", n)
	}
	// slskd moves the finished file: seen at once, with no wait for the throttle.
	final := filepath.Join(down, "Metallica")
	_ = os.MkdirAll(final, 0o755)
	_ = os.WriteFile(filepath.Join(final, `03 Bitch (_Rough Mix_).flac`), content(), 0o644)
	_ = os.Remove(part)
	if _, ok := s.finished("peer", track); !ok {
		t.Fatal("the finished file is not seen when the partial goes")
	}
	before := s.scans.Load()
	for i := 0; i < 100; i++ {
		if _, ok := s.finished("peer", track); !ok {
			t.Fatal("lost")
		}
	}
	if n := s.scans.Load() - before; n != 0 {
		t.Errorf("a found path is not scanned for again: %d scans", n)
	}
}
