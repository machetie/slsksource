package serve

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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
	// states is the transfer state slskd reports per user (state: for the rest).
	states map[string]string
	// refuseAfter delays the refusal, as a slskd that takes a while to fail.
	refuseAfter time.Duration
	// trSize is the size slskd reports in its transfer records (0: none).
	trSize int64
}

func (f *fakeDaemon) Download(ctx context.Context, user, filename string, size int64) error {
	f.mu.Lock()
	f.downloads++
	f.asked = append(f.asked, user)
	cb, perUser := f.onStart, f.onUser
	refused, silent := f.refuse[user], f.silent[user]
	f.mu.Unlock()
	if refused {
		time.Sleep(f.refuseAfter)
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
	st := f.state
	if v, ok := f.states[user]; ok {
		st = v
	}
	return slskd.Transfer{Filename: filename, State: st, Size: f.trSize}, st != "", nil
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
	// The next play may try again once the cool-down is over.
	endCooldown(s)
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

// deliver makes the fake slskd write the file the way the second user's copy lands.
func deliver(d *fakeDaemon, inc, down, user string) {
	d.onUser = func(u string) {
		if u != user {
			return
		}
		dir := filepath.Join(inc, user, "share", "Metallica - Load")
		_ = os.MkdirAll(dir, 0o755)
		p := filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`)
		_ = os.WriteFile(p, content(), 0o644)
		final := filepath.Join(down, "Metallica - Load")
		_ = os.MkdirAll(final, 0o755)
		_ = os.Rename(p, filepath.Join(final, `03 Bitch (_Rough Mix_).flac`))
	}
}

func captureLog(t *testing.T) *strings.Builder {
	var b strings.Builder
	var mu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return b.Write(p) }))
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &b
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

func TestARefusedTransferForTheOnlyUploaderFailsAtOnceAndSaysWhy(t *testing.T) {
	logs := captureLog(t)
	s, d, _, _ := setup(t)
	s.FirstByte = 5 * time.Second
	d.refuse = map[string]bool{"peer": true}
	started := time.Now()
	resp, _ := get(t, s, "")
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if took := time.Since(started); took > time.Second {
		t.Errorf("a refusal must not wait for the first-byte timer: %s", took)
	}
	line := ""
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "refused the transfer") && strings.Contains(l, "from peer") {
			line = l
		}
	}
	for _, want := range []string{"Bitch", "from peer", "slskd refused the transfer (slskd answered 500", "no other user has this file"} {
		if !strings.Contains(line, want) {
			t.Errorf("log line lacks %q: %q", want, line)
		}
	}
}

func TestAPlayArrivingWhileTheStartIsStillBeingRefusedFailsAtOnceToo(t *testing.T) {
	// Ether's open starts the download in the background and its /play comes a
	// moment later: the refusal lands while /play is already waiting.
	s, d, _, _ := setup(t)
	s.FirstByte = 5 * time.Second
	s.Stall = 5 * time.Second
	d.refuse = map[string]bool{"peer": true}
	d.refuseAfter = 150 * time.Millisecond
	errc := make(chan error, 1)
	go func() { errc <- s.Start(context.Background(), "peer", track) }()
	time.Sleep(30 * time.Millisecond)
	started := time.Now()
	resp, _ := get(t, s, "")
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if took := time.Since(started); took > time.Second {
		t.Errorf("failed only after %s", took)
	}
	if err := <-errc; err == nil {
		t.Error("the background start reports the refusal")
	}
}

func TestARejectedTransferMovesToTheNextUserWithoutWaitingForTheFirstByteTimer(t *testing.T) {
	s, d, down, inc := setup(t)
	s.FirstByte = 5 * time.Second
	second := library.File{Path: track.Path, Remote: `share\Metallica - Load\03 Bitch ("Rough Mix").flac`, Size: track.Size}
	s.Alternates = func(string, library.File) []Source { return []Source{{User: "second", File: second}} }
	d.states = map[string]string{"peer": "Completed, Rejected"}
	deliver(d, inc, down, "second")
	started := time.Now()
	resp, body := get(t, s, "")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, content()) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	if took := time.Since(started); took > 1500*time.Millisecond {
		t.Errorf("rejected: the next user is tried at once, took %s", took)
	}
	if len(d.asked) != 2 || d.asked[1] != "second" {
		t.Errorf("asked %v", d.asked)
	}
	// The same, with nobody to go to: an immediate failure.
	s2, d2, _, _ := setup(t)
	s2.FirstByte = 5 * time.Second
	d2.states = map[string]string{"peer": "Completed, Rejected"}
	started = time.Now()
	if resp, _ := get(t, s2, ""); resp.StatusCode != http.StatusBadGateway || time.Since(started) > 1500*time.Millisecond {
		t.Errorf("a rejected only copy fails at once: %d after %s", resp.StatusCode, time.Since(started))
	}
}

func TestWhenTheLastKnownUserFailsOneExtraSearchFindsAnother(t *testing.T) {
	s, d, down, inc := setup(t)
	s.FirstByte = 5 * time.Second
	d.refuse = map[string]bool{"peer": true}
	deliver(d, inc, down, "rescued")
	var mu sync.Mutex
	calls := 0
	s.Rescue = func(ctx context.Context, f library.File) ([]Source, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		time.Sleep(100 * time.Millisecond)
		rf := library.File{Path: f.Path, Remote: `share\Metallica - Load\03 Bitch ("Rough Mix").flac`, Size: f.Size}
		return []Source{{User: "peer", File: f}, {User: "rescued", File: rf}}, nil // the failed user is ignored
	}
	// The background start and /play both hit the failure: still one search.
	errc := make(chan error, 1)
	go func() { errc <- s.Start(context.Background(), "peer", track) }()
	resp, body := get(t, s, "")
	<-errc
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, content()) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Errorf("one rescue search, got %d", calls)
	}
	if got := strings.Join(d.asked, ","); !strings.HasPrefix(got, "peer") || !strings.Contains(got, "rescued") {
		t.Errorf("asked %v", d.asked)
	}
}

func TestTheRescueSearchRunsOncePerFileAndTenMinutesAndAFailedUserIsSkippedOnRetry(t *testing.T) {
	logs := captureLog(t)
	s, d, _, _ := setup(t)
	s.FirstByte = 5 * time.Second
	d.refuse = map[string]bool{"peer": true}
	calls := 0
	s.Rescue = func(ctx context.Context, f library.File) ([]Source, error) {
		calls++
		return nil, errors.New("too many Soulseek searches in a short while")
	}
	for i := 0; i < 2; i++ {
		started := time.Now()
		if resp, _ := get(t, s, ""); resp.StatusCode != http.StatusBadGateway || time.Since(started) > time.Second {
			t.Fatalf("attempt %d: %d after %s", i, resp.StatusCode, time.Since(started))
		}
	}
	if calls != 1 {
		t.Errorf("one rescue search per file per 10 minutes, got %d", calls)
	}
	if !strings.Contains(logs.String(), "rescue search did not run: too many Soulseek searches") {
		t.Errorf("the skipped search is logged: %s", logs.String())
	}
	// Ten minutes later it may search again.
	s.mu.Lock()
	for _, p := range s.plays {
		p.rescuedAt = time.Now().Add(-11 * time.Minute)
		p.coolUntil = time.Time{}
	}
	s.mu.Unlock()
	_, _ = get(t, s, "")
	if calls != 2 {
		t.Errorf("a new rescue after ten minutes, got %d", calls)
	}
}

func TestARetryStartsWithADifferentUserThanTheOneThatFailed(t *testing.T) {
	s, d, down, inc := setup(t)
	s.FirstByte = 100 * time.Millisecond
	s.OpenLimit = 150 * time.Millisecond
	other := func(n string) library.File {
		return library.File{Path: track.Path, Remote: `share\` + n + `\Metallica - Load\03 Bitch ("Rough Mix").flac`, Size: track.Size}
	}
	s.Alternates = func(string, library.File) []Source {
		return []Source{{User: "second", File: other("b")}, {User: "third", File: other("c")}}
	}
	d.silent = map[string]bool{"peer": true, "second": true}
	deliver(d, inc, down, "third")
	started := time.Now()
	resp, _ := get(t, s, "")
	if resp.StatusCode != http.StatusBadGateway || time.Since(started) > time.Second {
		t.Fatalf("the first open ends within its limit: %d after %s", resp.StatusCode, time.Since(started))
	}
	resp, body := get(t, s, "")
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, content()) {
		t.Fatalf("retry: status %d, %d bytes", resp.StatusCode, len(body))
	}
	if got := strings.Join(d.asked, ","); got != "peer,second,third" {
		t.Errorf("the retry goes straight to the third user, not back to a dead one: %s", got)
	}
}

func TestAnOpenThatDeliversNothingFailsWithinItsLimit(t *testing.T) {
	s, d, _, _ := setup(t)
	s.FirstByte = time.Minute
	s.Stall = time.Minute
	s.OpenLimit = 200 * time.Millisecond
	d.silent = map[string]bool{"peer": true}
	started := time.Now()
	resp, _ := get(t, s, "")
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if took := time.Since(started); took < 150*time.Millisecond || took > time.Second {
		t.Errorf("took %s", took)
	}
}

// endCooldown ends every file's cool-down, as the passing of time would.
func endCooldown(s *Server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.plays {
		p.coolUntil = time.Time{}
	}
}
