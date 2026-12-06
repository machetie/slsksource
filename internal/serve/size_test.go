package serve

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// writeAt makes the file slskd would leave finished: n bytes of the test content pattern.
func writeFinished(t *testing.T, down string, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	dir := filepath.Join(down, "Metallica")
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return b
}

// A peer changed the file after sharing it: slskd's record has the real size.
func TestARealFileLargerThanAnnouncedIsServedWholeNotCut(t *testing.T) {
	s, d, down, _ := setup(t)
	d.state, d.trSize = "Completed, Succeeded", track.Size+5000
	all := writeFinished(t, down, int(track.Size)+5000)
	resp, body := get(t, s, "")
	if resp.StatusCode != http.StatusOK || len(body) != len(all) {
		t.Fatalf("status %d, %d of %d bytes", resp.StatusCode, len(body), len(all))
	}
}

func TestARealFileSmallerThanAnnouncedIsUsedAndThePeerIsNotDead(t *testing.T) {
	s, d, down, _ := setup(t)
	d.state, d.trSize = "Completed, Succeeded", track.Size-5000
	all := writeFinished(t, down, int(track.Size)-5000)
	resp, body := get(t, s, "")
	if resp.StatusCode != http.StatusOK || len(body) != len(all) {
		t.Fatalf("status %d, %d of %d bytes", resp.StatusCode, len(body), len(all))
	}
	if s.Dead("peer", track) {
		t.Error("the peer delivered the whole file and is marked dead")
	}
}
