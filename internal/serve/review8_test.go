package serve

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
)

// zlloop: Ether-like request loop: each request lasts up to ctxTo, the next comes gap after the previous ended,
// until until elapses. It records the time of the first sight of failures>0.
type zlres struct {
	judgedAt time.Duration // since t0; 0: never
	log      []string
}

func zlLoop(s *Server, t0 time.Time, until time.Duration, rng string, ctxTo, gap time.Duration, id string, res *zlres, mu *sync.Mutex) {
	for time.Since(t0) < until {
		ctx, c := context.WithTimeout(context.Background(), ctxTo)
		st, n := zhplay(s, ctx, "a", rng)
		c()
		fail, _, _, _, _ := zfstate(s, "a")
		mu.Lock()
		if fail > 0 && res.judgedAt == 0 {
			res.judgedAt = time.Since(t0)
		}
		res.log = append(res.log, fmt.Sprintf("%s @%v: %d/%d failures=%d", id, time.Since(t0).Round(10*time.Millisecond), st, n, fail))
		mu.Unlock()
		time.Sleep(gap)
	}
}

// B1: a delivered 10000 bytes at 100 ms and stopped for good. kind: "seek", "play", "both".
func zlDead(t *testing.T, kind string, nsrc2 bool) {
	t.Parallel()
	var alts []string
	if nsrc2 {
		alts = []string{"b"}
	}
	s, f, clk, _, inc := tsetup(t, alts...)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 3 * time.Second
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	ziAppend(inc, "a", zdata(10000))
	clk.advance(10 * time.Second)
	t0 := time.Now()
	var mu sync.Mutex
	var res zlres
	var wg sync.WaitGroup
	run := func(rng, id string, ctxTo time.Duration) {
		wg.Add(1)
		go func() { defer wg.Done(); zlLoop(s, t0, 9*time.Second, rng, ctxTo, 170*time.Millisecond, id, &res, &mu) }()
	}
	if kind == "seek" || kind == "both" {
		run("bytes=50000-", "seek1", 5*time.Second)
	}
	if kind == "play" || kind == "both" {
		run("", "play1", 8*time.Second)
	}
	wg.Wait()
	fail, bad, cool, _, tried := zfstate(s, "a")
	t.Logf("kind %s alt=%v: judgedAt=%v (last growth at 0 s, Stall 3 s, open 0.8 s) failures=%d bad=%v cool=%v tried=%d a=%d b=%d", kind, nsrc2, res.judgedAt.Round(10*time.Millisecond), fail, bad, cool, tried, f.n("a"), f.n("b"))
	for _, l := range res.log {
		t.Log("   ", l)
	}
	if nsrc2 {
		// b is silent with nothing on disk: it is judged by the first-byte wait (clock is not advancing) -> stays asked, once.
		if f.n("a") != 1 || f.n("b") > 1 {
			t.Errorf("asked: a=%d b=%d", f.n("a"), f.n("b"))
		}
		return
	}
	if fail != 1 || f.n("a") != 1 {
		t.Errorf("dead user not judged exactly once: failures %d downloads %d", fail, f.n("a"))
	}
	if res.judgedAt < 2900*time.Millisecond || res.judgedAt > 3*time.Second+800*time.Millisecond+1200*time.Millisecond {
		t.Errorf("judged at %v, want about 3.1 s plus at most one open limit", res.judgedAt)
	}
}

func TestZLDeadSeekOnly(t *testing.T) { zlDead(t, "seek", false) }
func TestZLDeadPlayOnly(t *testing.T) { zlDead(t, "play", false) }
func TestZLDeadBoth(t *testing.T)     { zlDead(t, "both", false) }
func TestZLDeadSeekTwoSources(t *testing.T) {
	zlDead(t, "seek", true)
}
func TestZLDeadBothTwoSources(t *testing.T) { zlDead(t, "both", true) }

// B2: a pauses P < Stall, then finishes. Playing request + seekers (retrying), b exists. Nobody blamed, no Download to b, byte-exact.
func TestZLPause(t *testing.T) {
	for _, pause := range []time.Duration{1000 * time.Millisecond, 2000 * time.Millisecond, 2700 * time.Millisecond} {
		for _, withSeek := range []bool{false, true} {
			t.Run(fmt.Sprintf("%v/seek=%v", pause, withSeek), func(t *testing.T) {
				t.Parallel()
				s, f, clk, down, inc := tsetup(t, "b")
				s.OpenLimit = 800 * time.Millisecond
				s.Stall = 3 * time.Second
				s.RescueWait = time.Second
				f.dl = func(ctx context.Context, user string, n int) error { return nil }
				if err := s.Start(context.Background(), "a", zfile); err != nil {
					t.Fatal(err)
				}
				data := zdata(zfile.Size)
				ziAppend(inc, "a", data[:10000])
				clk.advance(10 * time.Second)
				go func() {
					time.Sleep(100 * time.Millisecond)
					for i := 1; i < 4; i++ {
						ziAppend(inc, "a", data[i*10000:(i+1)*10000])
						time.Sleep(50 * time.Millisecond)
					}
					time.Sleep(pause)
					for i := 4; i < 10; i++ {
						ziAppend(inc, "a", data[i*10000:(i+1)*10000])
						time.Sleep(50 * time.Millisecond)
					}
					os.MkdirAll(filepath.Join(down, "Album"), 0o755)
					os.Rename(filepath.Join(inc, "a", "Album", "01 Song.flac"), filepath.Join(down, "Album", "01 Song.flac"))
				}()
				t0 := time.Now()
				var mu sync.Mutex
				var res zlres
				var wg sync.WaitGroup
				var st1, n1 int
				wg.Add(1)
				go func() {
					defer wg.Done()
					ctx, c := context.WithTimeout(context.Background(), 9*time.Second)
					defer c()
					st1, n1 = zhplay(s, ctx, "a", "")
				}()
				if withSeek {
					wg.Add(1)
					go func() {
						defer wg.Done()
						zlLoop(s, t0, 5*time.Second, "bytes=99000-", 5*time.Second, 170*time.Millisecond, "seek", &res, &mu)
					}()
				}
				wg.Wait()
				fail, bad, cool, _, _ := zfstate(s, "a")
				t.Logf("pause %v seek=%v: play %d/%d failures=%d bad=%v cool=%v a=%d b=%d", pause, withSeek, st1, n1, fail, bad, cool, f.n("a"), f.n("b"))
				if st1 != 200 || n1 != int(zfile.Size) || len(bad) > 0 || f.n("b") > 0 || f.n("a") > 1 {
					t.Errorf("pause %v seek=%v: playback cut or user blamed", pause, withSeek)
				}
			})
		}
	}
}

// B3: pass 2 after a user died: a delivered 10000 and died; judged; cool-down over; asked again; this time it
// starts to deliver (the rest) only after `queue`. A player from 0 and a seeker. Does the seeker cut the play?
func TestZLSecondPassSeekerJudgesAtOpenLimit(t *testing.T) {
	t.Parallel()
	s, f, clk, down, inc := tsetup(t)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 3 * time.Second
	s.RescueWait = 300 * time.Millisecond
	data := zdata(zfile.Size)
	var pass2 time.Time
	_ = pass2
	var mu sync.Mutex
	f.dl = func(ctx context.Context, user string, n int) error {
		if n == 2 {
			mu.Lock()
			pass2 = time.Now()
			mu.Unlock()
			go func() {
				time.Sleep(1500 * time.Millisecond) // queued behind others for 1.5 s (< Stall 3 s, > open limit 0.8 s)
				for i := 1; i < 10; i++ {
					ziAppend(inc, "a", data[i*10000:(i+1)*10000])
					time.Sleep(50 * time.Millisecond)
				}
				os.MkdirAll(filepath.Join(down, "Album"), 0o755)
				os.Rename(filepath.Join(inc, "a", "Album", "01 Song.flac"), filepath.Join(down, "Album", "01 Song.flac"))
			}()
		}
		return nil
	}
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(10 * time.Second)
	ziAppend(inc, "a", data[:10000])
	// pass 1: only a player; a is judged by the stall rule
	ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
	st, n := zhplay(s, ctx, "a", "")
	c()
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("pass 1: %d/%d failures=%d bad=%v cool=%v a=%d", st, n, fail, bad, cool, f.n("a"))
	clk.advance(61 * time.Second)
	stopc := make(chan struct{})
	defer close(stopc)
	ziFakeSeconds(clk, stopc, 100*time.Millisecond, 3*time.Second) // first byte 9 s = 0.3 s real
	// pass 2: player from 0 and seeker
	var wg sync.WaitGroup
	var st1, n1, st2, n2 int
	wg.Add(2)
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 9*time.Second)
		defer c()
		st1, n1 = zhplay(s, ctx, "a", "")
	}()
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 9*time.Second)
		defer c()
		st2, n2 = zhplay(s, ctx, "a", "bytes=99000-")
	}()
	wg.Wait()
	fail, bad, cool, _, _ = zfstate(s, "a")
	t.Logf("pass 2: player %d/%d seeker %d/%d failures=%d bad=%v cool=%v a=%d", st1, n1, st2, n2, fail, bad, cool, f.n("a"))
	if st1 != 200 || n1 != int(zfile.Size) {
		t.Errorf("player cut in pass 2 although a delivered after 1.5 s (< Stall)")
	}
}

// B4: the partial shrinks (restart from zero) and regrows slowly.
func TestZLShrink(t *testing.T) {
	t.Parallel()
	s, f, clk, down, inc := tsetup(t)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 3 * time.Second
	data := zdata(zfile.Size)
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	ziAppend(inc, "a", data[:40000])
	clk.advance(10 * time.Second)
	pp := filepath.Join(inc, "a", "Album", "01 Song.flac")
	go func() {
		time.Sleep(500 * time.Millisecond)
		os.Remove(pp) // slskd restarts from zero
		// regrow 2000 B per 100 ms: passes 40000 after 2 s; the whole file in 5 s
		for i := 0; i < 50; i++ {
			ziAppend(inc, "a", data[i*2000:(i+1)*2000])
			time.Sleep(100 * time.Millisecond)
		}
		os.MkdirAll(filepath.Join(down, "Album"), 0o755)
		os.Rename(pp, filepath.Join(down, "Album", "01 Song.flac"))
	}()
	var wg sync.WaitGroup
	var st1, n1 int
	t0 := time.Now()
	var mu sync.Mutex
	var res zlres
	wg.Add(2)
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 12*time.Second)
		defer c()
		st1, n1 = zhplay(s, ctx, "a", "")
	}()
	go func() {
		defer wg.Done()
		zlLoop(s, t0, 6*time.Second, "bytes=99000-", 5*time.Second, 170*time.Millisecond, "seek", &res, &mu)
	}()
	wg.Wait()
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("shrink: play %d/%d failures=%d bad=%v cool=%v a=%d", st1, n1, fail, bad, cool, f.n("a"))
	for _, l := range res.log {
		t.Log("  ", l)
	}
}

// B5: requests far apart: R1 sees the file at 1000 bytes; user keeps delivering until 2 s and dies; R2 comes at 4 s.
func TestZLRareRequests(t *testing.T) {
	t.Parallel()
	s, f, clk, _, inc := tsetup(t)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 3 * time.Second
	data := zdata(zfile.Size)
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(10 * time.Second)
	go func() {
		for i := 0; i < 20; i++ {
			ziAppend(inc, "a", data[i*1000:(i+1)*1000])
			time.Sleep(100 * time.Millisecond)
		}
	}()
	t0 := time.Now()
	var mu sync.Mutex
	var res zlres
	time.Sleep(50 * time.Millisecond)
	ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
	zhplay(s, ctx, "a", "bytes=90000-") // R1 at 0.05 .. 0.85
	c()
	time.Sleep(3200 * time.Millisecond) // R2 at ~4.05 s: a last wrote at 2.0 s
	zlLoop(s, t0, 12*time.Second, "bytes=90000-", 5*time.Second, 170*time.Millisecond, "seek", &res, &mu)
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("rare: judgedAt=%v (last growth at 2.0 s; ideal 5.0 s) failures=%d bad=%v cool=%v a=%d", res.judgedAt.Round(10*time.Millisecond), fail, bad, cool, f.n("a"))
}

// B6: the finished file appears while a seeker waits.
func TestZLFinishedWhileSeeking(t *testing.T) {
	s, _, clk, down, inc := tsetup(t)
	s.OpenLimit = 2 * time.Second
	s.Stall = 5 * time.Second
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	ziAppend(inc, "a", zdata(1000))
	clk.advance(10 * time.Second)
	go func() {
		time.Sleep(100 * time.Millisecond)
		// tdeliver writes the same bytes over the partial from offset 0. The
		// partial is not removed first: a reader polling between a remove and
		// the re-create saw no file at all and failed the source (flaky under
		// -race). slskd's partial never vanishes mid-transfer like that.
		tdeliver(inc, down, "a", zfile.Size, 20*time.Millisecond)
	}()
	r := httptest.NewRequest(http.MethodGet, "/play", nil)
	r.Header.Set("Range", "bytes=95000-")
	w := httptest.NewRecorder()
	s.Play(w, r, "a", zfile)
	want := zdata(zfile.Size)[95000:]
	if w.Code != 206 || string(w.Body.Bytes()) != string(want) {
		t.Errorf("seeker got %d, %d bytes", w.Code, w.Body.Len())
	}
	fail, bad, _, _, _ := zfstate(s, "a")
	if fail != 0 || len(bad) != 0 {
		t.Errorf("blamed: %d %v", fail, bad)
	}
}

// B7: a stale partial for BOTH sources (so sizeUser flips at each first sight); only seeking requests. Judged?
func TestZLSizeUserSwitch(t *testing.T) {
	t.Parallel()
	s, f, clk, _, inc := tsetup(t, "b")
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 3 * time.Second
	s.RescueWait = 200 * time.Millisecond
	ziAppend(inc, "a", zdata(5000))
	ziAppend(inc, "b", zdata(7000))
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(10 * time.Second)
	stopc := make(chan struct{})
	defer close(stopc)
	ziFakeSeconds(clk, stopc, 100*time.Millisecond, time.Second)
	t0 := time.Now()
	var mu sync.Mutex
	var res zlres
	zlLoop(s, t0, 12*time.Second, "bytes=50000-", 5*time.Second, 170*time.Millisecond, "seek", &res, &mu)
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("switch: judgedAt=%v failures=%d bad=%v cool=%v a=%d b=%d", res.judgedAt.Round(10*time.Millisecond), fail, bad, cool, f.n("a"), f.n("b"))
	for _, l := range res.log {
		t.Log("  ", l)
	}
	if fail != 1 || f.n("a") != 1 || f.n("b") != 1 {
		t.Errorf("want a and b asked once and one cool-down")
	}
}

var _ = library.File{}

// B8 (contract 8(ii), 11): a delivered 10000 bytes and died. Ether-like players from 0 that each live only 1.5 s
// (less than Stall 3 s; Ether abandons a stalled play and asks again after ~170 ms scaled). Each new request re-reads the
// 10000 bytes already on disk, which restarts ITS lastProgress; the shared growth clock is not consulted by the playing
// request's stall rule. Is a ever judged?
func TestZLShortLivedPlayersNeverJudge(t *testing.T) {
	for _, life := range []time.Duration{1500 * time.Millisecond, 2500 * time.Millisecond} {
		t.Run(life.String(), func(t *testing.T) {
			t.Parallel()
			s, f, clk, _, inc := tsetup(t)
			s.OpenLimit = 800 * time.Millisecond
			s.Stall = 3 * time.Second
			if err := s.Start(context.Background(), "a", zfile); err != nil {
				t.Fatal(err)
			}
			ziAppend(inc, "a", zdata(10000))
			clk.advance(10 * time.Second)
			t0 := time.Now()
			var mu sync.Mutex
			var res zlres
			zlLoop(s, t0, 13*time.Second, "", life, 170*time.Millisecond, "play", &res, &mu)
			fail, bad, cool, _, _ := zfstate(s, "a")
			t.Logf("life %v: after 13 s (last growth at 0, Stall 3 s): judgedAt=%v failures=%d bad=%v cool=%v a=%d", life, res.judgedAt, fail, bad, cool, f.n("a"))
			if fail == 0 {
				t.Errorf("life %v: dead user never judged in 13 s (4 x Stall) while requests kept arriving", life)
			}
		})
	}
}
