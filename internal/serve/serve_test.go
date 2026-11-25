package serve

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

type fakeDaemon struct {
	mu        sync.Mutex
	downloads int
	state     string
	onStart   func()
	// refuse lists users slskd cannot reach; asked records who was asked.
	refuse map[string]bool
	silent map[string]bool
	asked  []string
	onUser func(user string)
}

func (f *fakeDaemon) Download(ctx context.Context, user, filename string, size int64) error {
	f.mu.Lock()
	f.downloads++
	f.asked = append(f.asked, user)
	cb, perUser := f.onStart, f.onUser
	refused, silent := f.refuse[user], f.silent[user]
	f.mu.Unlock()
	if refused {
		return errors.New("slskd answered 500: failed to connect to user")
	}
	if silent {
		return nil // accepted, then nothing ever arrives
	}
	if perUser != nil {
		go perUser(user)
	} else if cb != nil {
		go cb()
	}
	return nil
}

func (f *fakeDaemon) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slskd.Transfer{Filename: filename, State: f.state}, f.state != "", nil
}

func setup(t *testing.T) (*Server, *fakeDaemon, string, string) {
	root := t.TempDir()
	down, inc := filepath.Join(root, "downloads"), filepath.Join(root, "incomplete")
	_ = os.MkdirAll(down, 0o755)
	_ = os.MkdirAll(inc, 0o755)
	d := &fakeDaemon{}
	s := &Server{Daemon: func() Daemon { return d }, DownloadsDir: func() string { return down }, IncompleteDir: func() string { return inc }, Stall: 600 * time.Millisecond, Poll: 10 * time.Millisecond}
	return s, d, down, inc
}

// The remote name has characters slskd replaces on disk.
// slskd also leaves the share's "@@..." root out of the incomplete path.
var track = library.File{Path: `03 Bitch ("Rough Mix").flac`, Remote: `@@abcde\music\Metallica\03 Bitch ("Rough Mix").flac`, Size: 300_000}

func content() []byte {
	b := make([]byte, track.Size)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

func get(t *testing.T, s *Server, rng string) (*http.Response, []byte) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.Play(w, r, "peer", track) }))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestAFinishedDownloadIsServedFromDiskWithoutAskingSlskd(t *testing.T) {
	s, d, down, _ := setup(t)
	dir := filepath.Join(down, "Metallica")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content(), 0o644)
	resp, body := get(t, s, "bytes=100-199")
	if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, content()[100:200]) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	if resp.Header.Get("Content-Type") != "audio/flac" {
		t.Errorf("content type %q", resp.Header.Get("Content-Type"))
	}
	if d.downloads != 0 {
		t.Errorf("no download for a file already here, got %d", d.downloads)
	}
}

func TestAFileStillArrivingIsStreamedAsItGrowsThenFromItsFinalPlace(t *testing.T) {
	s, d, down, inc := setup(t)
	all := content()
	d.onStart = func() {
		dir := filepath.Join(inc, "peer", "music", "Metallica")
		_ = os.MkdirAll(dir, 0o755)
		p := filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`)
		f, _ := os.Create(p)
		for off := 0; off < len(all); off += 60_000 {
			end := min(off+60_000, len(all))
			_, _ = f.Write(all[off:end])
			_ = f.Sync()
			time.Sleep(30 * time.Millisecond)
		}
		f.Close()
		// slskd moves a finished file to the downloads folder.
		final := filepath.Join(down, "Metallica")
		_ = os.MkdirAll(final, 0o755)
		_ = os.Rename(p, filepath.Join(final, `03 Bitch (_Rough Mix_).flac`))
	}
	resp, body := get(t, s, "")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, all) {
		t.Fatalf("status %d, got %d of %d bytes", resp.StatusCode, len(body), len(all))
	}
	if resp.ContentLength != track.Size {
		t.Errorf("the full length is promised up front: %d", resp.ContentLength)
	}
	// A second reader of the same file starts no second download.
	_, tail := get(t, s, "bytes=-1000")
	if !bytes.Equal(tail, all[len(all)-1000:]) {
		t.Errorf("tail: %d bytes", len(tail))
	}
	if d.downloads != 1 {
		t.Errorf("one download, got %d", d.downloads)
	}
}

func TestATransferThatSlskdGaveUpOnFailsThePlay(t *testing.T) {
	s, d, _, _ := setup(t)
	d.state = "Completed, Errored"
	started := time.Now()
	resp, _ := get(t, s, "")
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if time.Since(started) > 400*time.Millisecond {
		t.Errorf("a dead transfer is noticed before the stall timeout: %s", time.Since(started))
	}
	// The next play may try again.
	_, _ = get(t, s, "")
	if d.downloads != 2 {
		t.Errorf("a failed download can be started again, got %d", d.downloads)
	}
}

func TestRangesOutsideTheFileAreRefused(t *testing.T) {
	s, _, _, _ := setup(t)
	resp, _ := get(t, s, "bytes=999999999-")
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestAnotherUsersCopyIsUsedWhenTheFirstCannotBeReachedOrNeverStarts(t *testing.T) {
	all := content()
	run := func(mode string) (*fakeDaemon, *http.Response, []byte, time.Duration) {
		s, d, down, inc := setup(t)
		s.FirstByte = 150 * time.Millisecond
		second := library.File{Path: track.Path, Remote: `share\Metallica - Load\03 Bitch ("Rough Mix").flac`, Size: track.Size}
		s.Alternates = func(user string, f library.File) []Source {
			return []Source{{User: "second", File: second}}
		}
		if mode == "refused" {
			d.refuse = map[string]bool{"peer": true}
		} else {
			d.silent = map[string]bool{"peer": true}
		}
		d.onUser = func(user string) {
			dir := filepath.Join(inc, "second", "share", "Metallica - Load")
			_ = os.MkdirAll(dir, 0o755)
			p := filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`)
			_ = os.WriteFile(p, all, 0o644)
			time.Sleep(30 * time.Millisecond)
			final := filepath.Join(down, "Metallica - Load")
			_ = os.MkdirAll(final, 0o755)
			_ = os.Rename(p, filepath.Join(final, `03 Bitch (_Rough Mix_).flac`))
		}
		started := time.Now()
		resp, body := get(t, s, "")
		return d, resp, body, time.Since(started)
	}
	for _, mode := range []string{"refused", "silent"} {
		d, resp, body, took := run(mode)
		if resp.StatusCode != http.StatusOK || !bytes.Equal(body, all) {
			t.Fatalf("%s: status %d, %d of %d bytes", mode, resp.StatusCode, len(body), len(all))
		}
		if len(d.asked) != 2 || d.asked[0] != "peer" || d.asked[1] != "second" {
			t.Errorf("%s: the first user, then the second: %v", mode, d.asked)
		}
		if took > 2*time.Second {
			t.Errorf("%s: the switch must come well inside Ether's 30 s: %s", mode, took)
		}
	}
}
