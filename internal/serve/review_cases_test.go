package serve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

type tfake struct {
	mu    sync.Mutex
	downs map[string]int
	calls int
	dl    func(ctx context.Context, user string, n int) error
	tr    func(user string) (slskd.Transfer, bool, error)
	trc   func(ctx context.Context, user string) (slskd.Transfer, bool, error)
}

func (f *tfake) Download(ctx context.Context, user, filename string, size int64) error {
	f.mu.Lock()
	f.calls++
	f.downs[user]++
	n := f.downs[user]
	dl := f.dl
	f.mu.Unlock()
	if dl != nil {
		return dl(ctx, user, n)
	}
	return nil
}
func (f *tfake) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	f.mu.Lock()
	tr, trc := f.tr, f.trc
	f.mu.Unlock()
	if trc != nil {
		return trc(ctx, user)
	}
	if tr != nil {
		return tr(user)
	}
	return slskd.Transfer{}, false, nil
}
func (f *tfake) n(user string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.downs[user] }

func tsetup(t *testing.T, alts ...string) (*Server, *tfake, *zclock, string, string) {
	root := t.TempDir()
	down, inc := filepath.Join(root, "down"), filepath.Join(root, "inc")
	os.MkdirAll(down, 0o755)
	os.MkdirAll(inc, 0o755)
	f := &tfake{downs: map[string]int{}}
	clk := &zclock{}
	s := &Server{Daemon: func() Daemon { return f }, DownloadsDir: func() string { return down }, IncompleteDir: func() string { return inc },
		Stall: 600 * time.Millisecond, Poll: 5 * time.Millisecond, OpenLimit: 2 * time.Second, now: clk.now, BusyWait: 300 * time.Millisecond}
	if len(alts) > 0 {
		s.Alternates = func(user string, file library.File) []Source {
			var out []Source
			for _, a := range alts {
				out = append(out, Source{User: a, File: file})
			}
			return out
		}
	}
	return s, f, clk, down, inc
}

func tplay(s *Server, ctx context.Context, user string) (int, int) {
	r := httptest.NewRequest(http.MethodGet, "/play", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	s.Play(w, r, user, zfile)
	return w.Code, w.Body.Len()
}

func tdeliver(inc, down, user string, size int64, step time.Duration) {
	data := zdata(size)
	pp := filepath.Join(inc, user, "Album", "01 Song.flac")
	os.MkdirAll(filepath.Dir(pp), 0o755)
	fh, _ := os.OpenFile(pp, os.O_CREATE|os.O_WRONLY, 0o644)
	for off := int64(0); off < size; off += size / 10 {
		fh.WriteAt(data[off:off+size/10], off)
		time.Sleep(step)
	}
	fh.Close()
	os.MkdirAll(filepath.Join(down, "Album"), 0o755)
	os.Rename(pp, filepath.Join(down, "Album", "01 Song.flac"))
}

// A request cancelled in the wait after slskd said "busy" leaves no attempt
// behind: slskd took nothing, so the next request asks it.
func TestZDBusyThenCancelStrandsAttempt(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error { return slskd.ErrBusy }
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	err := s.Start(ctx, "a", zfile)
	cancel()
	t.Logf("first Start: %v; downloads %d", err, f.n("a"))
	s.mu.Lock()
	p := s.plays["a\x00"+zremote]
	t.Logf("started zero=%v asking=%v failures=%d", p.started.IsZero(), p.asking, p.failures)
	s.mu.Unlock()
	// slskd is fine now; ask again every 5 s of fake time for 9 minutes
	f.dl = nil
	for i := 0; i < 100; i++ {
		clk.advance(5 * time.Second)
		if err := s.Start(context.Background(), "a", zfile); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("after 500 s of requests, Downloads that reached slskd after the busy one: %d (calls total %d)", f.n("a")-busyCalls(f), f.n("a"))
	if f.n("a") != 2 { // the busy one, and the one slskd then took
		t.Errorf("slskd was asked %d times", f.n("a"))
	}
	// a reader that stays 9 s (fake) and gets nothing fails the user, who was asked
	f.tr = func(user string) (slskd.Transfer, bool, error) { return slskd.Transfer{}, false, nil }
	go func() {
		for i := 0; i < 20; i++ {
			time.Sleep(10 * time.Millisecond)
			clk.advance(time.Second)
		}
	}()
	ctx2, c2 := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer c2()
	st, n := tplay(s, ctx2, "a")
	s.mu.Lock()
	t.Logf("play -> %d (%d bytes) failures=%d cool=%s reason=%q downloads=%d", st, n, p.failures, p.coolUntil.Sub(clk.now()), p.coolReason, f.n("a"))
	s.mu.Unlock()
}
func busyCalls(f *tfake) int { return 1 }

// F2: slow Download answer eats the first-byte budget: the user is dropped at once after slskd accepted.
func TestZDSlowAskEatsFirstByteBudget(t *testing.T) {
	s, f, clk, down, inc := tsetup(t, "b")
	f.dl = func(ctx context.Context, user string, n int) error {
		if user == "a" {
			clk.advance(12 * time.Second) // slskd took 12 s to answer
			go func() { time.Sleep(30 * time.Millisecond); tdeliver(inc, down, "a", zfile.Size, 20*time.Millisecond) }()
			f.mu.Lock()
			f.tr = func(u string) (slskd.Transfer, bool, error) {
				return slskd.Transfer{State: "Queued, Locally"}, u == "a", nil
			}
			f.mu.Unlock()
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, n := tplay(s, ctx, "a")
	t.Logf("play %d len %d; downloads a=%d b=%d", st, n, f.n("a"), f.n("b"))
	if f.n("b") != 0 {
		t.Errorf("user b was asked although a had just accepted the download and was delivering")
	}
}

// F3: a download that takes more than 10 minutes and is still arriving: a later request asks the same user again.
func TestZDLongDownloadAskedAgainAfterTenMinutes(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	pp := filepath.Join(inc, "a", "Album", "01 Song.flac")
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(pp), 0o755)
	os.WriteFile(pp, zdata(40000), 0o644)
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "InProgress", BytesTransferred: 40000}, true, nil
	}
	clk.advance(11 * time.Minute)
	os.WriteFile(pp, zdata(60000), 0o644) // still growing
	err := s.Start(context.Background(), "a", zfile)
	t.Logf("second Start after 11 min while the file is still arriving: err=%v downloads to a=%d", err, f.n("a"))
	if f.n("a") != 1 {
		t.Errorf("a asked %d times for a transfer that is in progress", f.n("a"))
	}
}

// A download request cut short, of which slskd then holds no record, is
// settled after a few seconds: the user counts as asked, the file cools for
// a minute, and is then asked for again. It is not left for ten minutes.
func TestZDCancelledAskStrands(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error {
		if n == 1 {
			<-ctx.Done() // slskd never got it
			return ctx.Err()
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err := s.Start(ctx, "a", zfile)
	cancel()
	t.Logf("cancelled Start: %v", err)
	for i := 0; i < 110; i++ {
		clk.advance(5 * time.Second)
		s.Start(context.Background(), "a", zfile)
	}
	t.Logf("after 550 s of fake time: downloads %d", f.n("a"))
	if f.n("a") != 2 {
		t.Errorf("downloads %d", f.n("a"))
	}
	clk.advance(60 * time.Second)
	s.Start(context.Background(), "a", zfile)
	t.Logf("after 10+ min: downloads %d", f.n("a"))
}

// F5: a request cancelled while waiting for another's rescue, as the rescue ends and the new source is asked.
func TestZDRescueWaiterCancelRace(t *testing.T) {
	t.Parallel()
	double := 0
	const runs = 400
	for i := 0; i < runs; i++ {
		s, f, _, _, _ := tsetup(t)
		s.RescueWait = time.Second
		var wctx context.Context
		var wcancel context.CancelFunc
		wctx, wcancel = context.WithCancel(context.Background())
		release := make(chan struct{})
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			<-release
			return []Source{{User: "z", File: file}}, nil
		}
		f.dl = func(ctx context.Context, user string, n int) error {
			if user == "a" {
				return errors.New("refused")
			}
			time.Sleep(5 * time.Millisecond) // z's ask takes a moment
			return nil
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); s.Start(context.Background(), "a", zfile) }() // R: rescuer
		time.Sleep(3 * time.Millisecond)
		go func() { defer wg.Done(); s.next(wctx, "a", zfile, Source{User: "a", File: zfile}, "waiter") }() // W waits
		time.Sleep(3 * time.Millisecond)
		close(release)
		wcancel()
		wg.Wait()
		// another request arrives while z may be in flight
		time.Sleep(time.Duration(i%4) * time.Millisecond)
		s.Start(context.Background(), "a", zfile)
		if f.n("z") > 1 {
			double++
		}
	}
	t.Logf("z asked twice in %d of %d runs", double, runs)
	if double > 0 {
		t.Errorf("z asked twice in %d of %d runs", double, runs)
	}
}

// F6: a source whose Download panics leaves asking set.
func TestZDPanicLeavesAsking(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error {
		if n == 1 {
			panic("boom")
		}
		return nil
	}
	func() {
		defer func() { recover() }()
		s.Start(context.Background(), "a", zfile)
	}()
	s.mu.Lock()
	p := s.plays["a\x00"+zremote]
	t.Logf("after panic: asking=%v started zero=%v", p.asking, p.started.IsZero())
	s.mu.Unlock()
	t0 := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	st, n := tplay(s, ctx, "a")
	t.Logf("play after panic: %d %d after %v (OpenLimit is %v)", st, n, time.Since(t0), s.OpenLimit)
}

var _ = atomic.Int32{}

// F8: slskd's own failure for the Start that asked: a second request that rode on that attempt later marks the user and cools the file.
func TestZDOwnFailureThenRiderCoolsFile(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	s.OpenLimit = 400 * time.Millisecond
	f.dl = func(ctx context.Context, user string, n int) error {
		time.Sleep(100 * time.Millisecond)
		return fmt.Errorf("%w: connection refused", slskd.ErrUnreachable)
	}
	var wg sync.WaitGroup
	var startErr error
	wg.Add(2)
	go func() { defer wg.Done(); startErr = s.Start(context.Background(), "a", zfile) }() // OpenStream's background Start
	time.Sleep(20 * time.Millisecond)
	var st, n int
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		st, n = tplay(s, ctx, "a") // Ether's /play, arrives while the Start is asking
	}()
	wg.Wait()
	s.mu.Lock()
	p := s.plays["a\x00"+zremote]
	t.Logf("Start err: %v ; play -> %d (%d bytes); failures=%d bad=%v tried=%v cool=%q downloads=%d", startErr, st, n, p.failures, p.bad, p.tried, p.coolReason, f.n("a"))
	failures := p.failures
	s.mu.Unlock()
	if failures != 0 {
		t.Errorf("slskd's own failure (ErrUnreachable) cooled the file: failures=%d", failures)
	}
}
