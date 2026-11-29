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
// finished one and blame nobody. Every k is tried; all of them land well
// inside OpenLimit (see TestR5FinishedMovedAtOpenLimit for that exit).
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

// The same move on the pass that crosses OpenLimit while the seeker is still
// at its first byte: with no partial left, that exit used to fail the source
// ("no byte arrived", 502) the moment it had finished. The move is made at
// the first incomplete-folder look later than OpenLimit after a time taken
// just before the request. That is the loop's partial() of the pass that
// crosses OpenLimit, or the OpenLimit exit's own partialSize() when the limit
// passes in between, or (the request began microseconds after that time)
// partial() a pass earlier. In every case the reader must find the finished
// file and blame nobody.
func TestR5FinishedMovedAtOpenLimit(t *testing.T) {
	data := zdata(zfile.Size)
	s, _, clk, down, inc := tsetup(t)
	s.OpenLimit = 100 * time.Millisecond
	s.Stall = 5 * time.Second
	pp := filepath.Join(inc, "a", "Album", "01 Song.flac")
	var t0 time.Time
	playing, moved := false, false
	s.IncompleteDir = func() string {
		if playing && !moved && time.Since(t0) > s.OpenLimit {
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
	defer cancel()
	r := httptest.NewRequest(http.MethodGet, "/play", nil).WithContext(ctx)
	r.Header.Set("Range", "bytes=95000-")
	w := httptest.NewRecorder()
	t0, playing = time.Now(), true
	s.Play(w, r, "a", zfile)
	if !moved {
		t.Fatal("the move never happened")
	}
	if w.Code != 206 || string(w.Body.Bytes()) != string(data[95000:]) {
		t.Errorf("seeker got %d, %d bytes: %q", w.Code, w.Body.Len(), w.Body.String())
	}
	if fail, bad, _, _, _ := zfstate(s, "a"); fail != 0 || len(bad) != 0 {
		t.Errorf("blamed: %d %v", fail, bad)
	}
}
