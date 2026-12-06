package serve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

// A symlink named like the wanted file, or a remote path full of "..", never
// leads out of the downloads folder.
func TestPathsDoNotEscapeTheDownloadFolders(t *testing.T) {
	s, _, _, inc := setup(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.flac")
	if err := os.WriteFile(secret, make([]byte, 300_000), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(inc, "peer", "Metallica")
	_ = os.MkdirAll(dir, 0o755)
	if err := os.Symlink(secret, filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`)); err != nil {
		t.Skip("no symlinks:", err)
	}
	if p, ok := s.partial("peer", track); ok {
		t.Errorf("a symlinked file was followed: %s", p)
	}
	// A folder symlink out of the tree.
	_ = os.Symlink(outside, filepath.Join(inc, "peer", "Linked"))
	if _, ok := s.partial("peer", library.File{Remote: `@@x\Linked\secret.flac`, Size: 300_000}); ok {
		t.Error("a symlinked folder was followed")
	}
	// Traversal in the remote name is only ever matched against real entries.
	evil := library.File{Remote: `..\..\..\etc\passwd`, Size: 10}
	if p, ok := s.partial("peer", evil); ok {
		t.Errorf("traversal resolved: %s", p)
	}
	if p, ok := s.Complete("peer", evil); ok {
		t.Errorf("traversal resolved: %s", p)
	}
}
