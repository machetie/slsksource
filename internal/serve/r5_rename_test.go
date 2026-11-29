package serve

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// slskd moves the finished file out of the incomplete folder while a seeker
// waits for its last bytes. The move is made, without any sleep, at the first
// look into the incomplete folder after the request's k-th look into the
// downloads folder, so for some k it lands between copyGrowing's finished() and
// partial() lookups: the reader then sees neither file. It must find the
// finished one and blame nobody. Every k is tried, so the window is hit
// whatever the order of the lookups.
func TestR5FinishedMovedBetweenLookups(t *testing.T) {
	data := zdata(zfile.Size)
	for k := 1; k <= 12; k++ {
		s, _, clk, down, inc := tsetup(t)
		s.OpenLimit = 2 * time.Second
		s.Stall = 5 * time.Second
		pp := filepath.Join(inc, "a", "Album", "01 Song.flac")
		playing, looks, armed, moved := false, 0, false, false
		s.DownloadsDir = func() string {
			if !playing {
				return down
			}
			if looks++; looks == k {
				armed = true
			}
			return down
		}
		s.IncompleteDir = func() string {
			if armed && !moved {
				moved = true
				fh, err := os.OpenFile(pp, os.O_WRONLY, 0o644)
				if err != nil {
					t.Error(err)
					return inc
				}
				fh.WriteAt(data[90000:], 90000)
				fh.Close()
				os.MkdirAll(filepath.Join(down, "Album"), 0o755)
				if err := os.Rename(pp, filepath.Join(down, "Album", "01 Song.flac")); err != nil {
					t.Error(err)
				}
			}
			return inc
		}
		if err := s.Start(context.Background(), "a", zfile); err != nil {
			t.Fatal(err)
		}
		ziAppend(inc, "a", data[:90000])
		clk.advance(10 * time.Second) // the source was asked longer than FirstByte ago
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		r := httptest.NewRequest(http.MethodGet, "/play", nil).WithContext(ctx)
		r.Header.Set("Range", "bytes=95000-")
		w := httptest.NewRecorder()
		playing = true // the lookups are counted from the request on
		s.Play(w, r, "a", zfile)
		cancel()
		if w.Code != 206 || string(w.Body.Bytes()) != string(data[95000:]) {
			t.Errorf("k=%d (moved=%v): seeker got %d, %d bytes: %q", k, moved, w.Code, w.Body.Len(), w.Body.String())
		}
		if fail, bad, _, _, _ := zfstate(s, "a"); fail != 0 || len(bad) != 0 {
			t.Errorf("k=%d: blamed: %d %v", k, fail, bad)
		}
	}
}
