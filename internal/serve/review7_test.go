package serve

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

func ziAppend(inc, user string, data []byte) {
	pp := filepath.Join(inc, user, "Album", "01 Song.flac")
	os.MkdirAll(filepath.Dir(pp), 0o755)
	fh, _ := os.OpenFile(pp, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	fh.Write(data)
	fh.Close()
}

func ziFakeSeconds(clk *zclock, stop chan struct{}, every time.Duration, step time.Duration) {
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(every):
				clk.advance(step)
			}
		}
	}()
}

func ziPlayN(s *Server, n int, user string, ctxTo time.Duration, rng string) (sts, lens []int) {
	sts, lens = make([]int, n), make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, c := context.WithTimeout(context.Background(), ctxTo)
			defer c()
			sts[i], lens[i] = zhplay(s, ctx, user, rng)
		}(i)
	}
	wg.Wait()
	return
}

func ziState(s *Server, user string) (started, unsure, asking bool, tried, bad int, failures int, cool bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.plays[user+"\x00"+zremote]
	return !p.started.IsZero(), p.unsure, p.asking, len(p.tried), len(p.bad), p.failures, p.coolUntil.After(s.clock())
}

// B1: the late test. A user that wrote a few bytes during the rescue search and then died:
// the play must fail exactly once (failures 1, one cool-down), a asked once, however many requests.
func TestZILateThenDies(t *testing.T) {
	t.Parallel()
	for _, nreq := range []int{1, 2, 4} {
		for rep := 0; rep < 3; rep++ {
			s, f, clk, _, inc := tsetup(t)
			s.RescueWait = 3 * time.Second
			s.OpenLimit = 20 * time.Second
			s.Stall = 700 * time.Millisecond
			var rescues sync.Mutex
			nres := 0
			s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
				rescues.Lock()
				nres++
				rescues.Unlock()
				select {
				case <-ctx.Done():
				case <-time.After(600 * time.Millisecond):
				}
				return nil, nil
			}
			if err := s.Start(context.Background(), "a", zfile); err != nil {
				t.Fatal(err)
			}
			clk.advance(10 * time.Second)
			go func() { time.Sleep(200 * time.Millisecond); ziAppend(inc, "a", zdata(10)) }()
			sts, lens := ziPlayN(s, nreq, "a", 8*time.Second, "")
			fail, bad, cool, _, tried := zfstate(s, "a")
			t.Logf("nreq %d rep %d: status %v bytes %v failures=%d bad=%v cool=%v tried=%d a=%d searches=%d", nreq, rep, sts, lens, fail, bad, cool, tried, f.n("a"), nres)
			if fail != 1 || !cool || f.n("a") != 1 || len(bad) != 1 {
				t.Errorf("nreq %d: want failures 1, cooling, 1 Download", nreq)
			}
		}
	}
}

// B2: a resumed download (partial already there, base 5): the record says ended, then slskd's retry delivers.
func TestZILateResumedPartialDelivers(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	s.RescueWait = 3 * time.Second
	s.OpenLimit = 20 * time.Second
	s.Stall = 2 * time.Second
	ziAppend(inc, "a", zdata(5))
	t0 := time.Now()
	f.tr = func(user string) (slskd.Transfer, bool, error) {
		if time.Since(t0) < 300*time.Millisecond {
			return slskd.Transfer{Filename: zremote, State: "Completed, TimedOut"}, true, nil
		}
		return slskd.Transfer{Filename: zremote, State: "InProgress", BytesTransferred: int64(time.Since(t0) / time.Millisecond)}, true, nil
	}
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		select {
		case <-ctx.Done():
		case <-time.After(600 * time.Millisecond):
		}
		return nil, nil
	}
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(10 * time.Second)
	go func() {
		time.Sleep(200 * time.Millisecond)
		data := zdata(zfile.Size)
		for off := 5; off < len(data); off += 10000 {
			end := min(off+10000, len(data))
			ziAppend(inc, "a", data[off:end])
			time.Sleep(30 * time.Millisecond)
		}
		down := filepath.Join(filepath.Dir(inc), "down")
		os.MkdirAll(filepath.Join(down, "Album"), 0o755)
		os.Rename(filepath.Join(inc, "a", "Album", "01 Song.flac"), filepath.Join(down, "Album", "01 Song.flac"))
	}()
	ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
	defer c()
	st, n := zhplay(s, ctx, "a", "")
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("status %d bytes %d failures=%d bad=%v cool=%v a=%d", st, n, fail, bad, cool, f.n("a"))
}

// B3: a stale partial that another process only touches is not delivery.
func TestZILateTouchIsNotDelivery(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	s.RescueWait = 3 * time.Second
	s.OpenLimit = 20 * time.Second
	s.Stall = 700 * time.Millisecond
	ziAppend(inc, "a", zdata(100))
	f.tr = func(user string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{Filename: zremote, State: "Completed, TimedOut"}, true, nil
	}
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		pp := filepath.Join(inc, "a", "Album", "01 Song.flac")
		os.Chtimes(pp, time.Now(), time.Now())
		time.Sleep(300 * time.Millisecond)
		return nil, nil
	}
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(10 * time.Second)
	sts, lens := ziPlayN(s, 1, "a", 6*time.Second, "")
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("status %v bytes %v failures=%d bad=%v cool=%v a=%d", sts, lens, fail, bad, cool, f.n("a"))
	if fail != 1 || !cool || f.n("a") != 1 {
		t.Errorf("touch counted as delivery")
	}
}

// B4: two sources; the file finishes (through a's old queued transfer) while b's rescue runs.
// Marks of b are withdrawn though b did nothing. Is anybody asked a second time in the same pass?
func TestZILateOtherUsersFileFinishes(t *testing.T) {
	s, f, clk, down, inc := tsetup(t, "b")
	s.RescueWait = 3 * time.Second
	s.OpenLimit = 20 * time.Second
	s.Stall = 700 * time.Millisecond
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		go tdeliver(inc, down, "a", zfile.Size, 5*time.Millisecond) // a's old transfer arrives
		time.Sleep(400 * time.Millisecond)
		return nil, nil
	}
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	ziFakeSeconds(clk, stop, 30*time.Millisecond, time.Second)
	ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
	defer c()
	st, n := zhplay(s, ctx, "a", "")
	fail, bad, cool, _, tried := zfstate(s, "a")
	t.Logf("status %d bytes %d failures=%d bad=%v cool=%v tried=%d a=%d b=%d", st, n, fail, bad, cool, tried, f.n("a"), f.n("b"))
	if st != 200 || n != int(zfile.Size) {
		t.Errorf("not played")
	}
	if f.n("a") > 1 || f.n("b") > 1 {
		t.Errorf("asked twice")
	}
}

// B5: after a late withdrawal with nobody left reading (rescuer left), is the play left judged by anybody?
func TestZILateRescuerLeavesNobodyReading(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	s.RescueWait = 3 * time.Second
	s.OpenLimit = 20 * time.Second
	s.Stall = 700 * time.Millisecond
	var nsearch atomic.Int32
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		nsearch.Add(1)
		ziAppend(inc, "a", zdata(10))
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
		return nil, ctx.Err()
	}
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(10 * time.Second)
	ctx, c := context.WithTimeout(context.Background(), 400*time.Millisecond)
	st, n := zhplay(s, ctx, "a", "")
	c()
	started, unsure, asking, tried, bad, fail, cool := ziState(s, "a")
	t.Logf("leaver: status %d bytes %d started=%v unsure=%v asking=%v tried=%d bad=%d failures=%d cool=%v a=%d", st, n, started, unsure, asking, tried, bad, fail, cool, f.n("a"))
	// a later request
	ctx2, c2 := context.WithTimeout(context.Background(), 4*time.Second)
	defer c2()
	st, n = zhplay(s, ctx2, "a", "")
	started, unsure, asking, tried, bad, fail, cool = ziState(s, "a")
	t.Logf("next request: status %d bytes %d started=%v tried=%d bad=%d failures=%d cool=%v a=%d", st, n, started, tried, bad, fail, cool, f.n("a"))
	t.Logf("searches run: %d (the first one's owner left having told nothing)", nsearch.Load())
	if f.n("a") != 1 {
		t.Errorf("a asked %d times", f.n("a"))
	}
}

// S1: a user delivered 10000 bytes and stopped for good; only seeking requests arrive (every 1.2 s).
// Who judges it, and when?
func TestZISeekDeadUserJudged(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 1500 * time.Millisecond // a user who has delivered is given up on after Stall without growth
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	ziFakeSeconds(clk, stop, 100*time.Millisecond, time.Second)
	go func() { time.Sleep(100 * time.Millisecond); ziAppend(inc, "a", zdata(10000)) }()
	t0 := time.Now()
	var mu sync.Mutex
	var log []string
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 400 * time.Millisecond)
			ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			st, n := zhplay(s, ctx, "a", "bytes=50000-")
			_, _, _, _, _, fail, cool := ziState(s, "a")
			mu.Lock()
			log = append(log, fmt.Sprintf("req %d (begun %v) ended %v: status %d bytes %d failures=%d cool=%v", i, time.Duration(i)*400*time.Millisecond, time.Since(t0).Round(10*time.Millisecond), st, n, fail, cool))
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	for _, l := range log {
		t.Log(l)
	}
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("end: failures=%d bad=%v cool=%v a=%d", fail, bad, cool, f.n("a"))
	if fail != 1 || f.n("a") != 1 {
		t.Errorf("dead user not judged exactly once: failures %d downloads %d", fail, f.n("a"))
	}
}

// S1b: only ONE seeking request ever (Ether gives up on it, the next one is 5 s later in production):
// a delivered a little during its wait and died. The request gets the free pass; then a second, later one.
func TestZISeekOneThenAnother(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 5 * time.Second
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	defer close(stop)
	ziFakeSeconds(clk, stop, 100*time.Millisecond, time.Second)
	go func() { time.Sleep(100 * time.Millisecond); ziAppend(inc, "a", zdata(10000)) }()
	for i := 0; i < 3; i++ {
		ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
		t0 := time.Now()
		st, n := zhplay(s, ctx, "a", "bytes=50000-")
		c()
		fail, bad, cool, _, _ := zfstate(s, "a")
		t.Logf("seek request %d: status %d bytes %d after %v: failures=%d bad=%v cool=%v a=%d", i, st, n, time.Since(t0).Round(10*time.Millisecond), fail, bad, cool, f.n("a"))
		time.Sleep(100 * time.Millisecond)
	}
}

// S2: a source switch during a seeker's wait; b delivers a little, then dies. b must be judged by the later request.
func TestZISeekSourceSwitch(t *testing.T) {
	s, f, clk, _, inc := tsetup(t, "b")
	s.OpenLimit = 1500 * time.Millisecond
	s.Stall = 5 * time.Second
	s.RescueWait = time.Second
	stop := make(chan struct{})
	defer close(stop)
	ziFakeSeconds(clk, stop, 50*time.Millisecond, time.Second)
	go func() { time.Sleep(700 * time.Millisecond); ziAppend(inc, "b", zdata(3000)) }()
	for i := 0; i < 3; i++ {
		ctx, c := context.WithTimeout(context.Background(), 6*time.Second)
		t0 := time.Now()
		st, n := zhplay(s, ctx, "a", "bytes=60000-")
		c()
		fail, bad, cool, _, _ := zfstate(s, "a")
		t.Logf("request %d: status %d bytes %d after %v failures=%d bad=%v cool=%v a=%d b=%d", i, st, n, time.Since(t0).Round(10*time.Millisecond), fail, bad, cool, f.n("a"), f.n("b"))
	}
	if f.n("a") > 1 || f.n("b") > 1 {
		t.Errorf("asked twice: a=%d b=%d", f.n("a"), f.n("b"))
	}
}

// S3: a reader first sees no partial (sizeFirst 0); a stale partial of b appears when play moves to b.
func TestZISeekStalePartialOfNextSource(t *testing.T) {
	s, f, clk, _, inc := tsetup(t, "b")
	s.OpenLimit = 1500 * time.Millisecond
	s.Stall = 5 * time.Second
	s.RescueWait = time.Second
	ziAppend(inc, "b", zdata(2000)) // stale, from an earlier day
	stop := make(chan struct{})
	defer close(stop)
	ziFakeSeconds(clk, stop, 50*time.Millisecond, time.Second)
	for i := 0; i < 3; i++ {
		ctx, c := context.WithTimeout(context.Background(), 6*time.Second)
		t0 := time.Now()
		st, n := zhplay(s, ctx, "a", "bytes=60000-")
		c()
		fail, bad, cool, _, _ := zfstate(s, "a")
		t.Logf("request %d: status %d bytes %d after %v failures=%d bad=%v cool=%v a=%d b=%d", i, st, n, time.Since(t0).Round(10*time.Millisecond), fail, bad, cool, f.n("a"), f.n("b"))
	}
	if f.n("a") > 1 || f.n("b") > 1 {
		t.Errorf("asked twice: a=%d b=%d", f.n("a"), f.n("b"))
	}
}

// N1: slskd refuses every Download as not connected / unreachable / busy. One play request: how many Downloads?
func TestZINotConnectedOneDownloadPerRequest(t *testing.T) {
	for _, e := range []error{slskd.ErrNotConnected, slskd.ErrUnreachable, slskd.ErrBusy} {
		s, f, _, _, _ := tsetup(t, "b")
		s.BusyWait = 20 * time.Millisecond
		s.OpenLimit = 600 * time.Millisecond
		f.dl = func(ctx context.Context, user string, n int) error { return fmt.Errorf("slskd said: %w", e) }
		ctx, c := context.WithTimeout(context.Background(), 3*time.Second)
		t0 := time.Now()
		st, n := zhplay(s, ctx, "a", "")
		c()
		started, _, _, tried, bad, fail, cool := ziState(s, "a")
		t.Logf("%v: status %d bytes %d in %v; Downloads a=%d b=%d started=%v tried=%d bad=%d failures=%d cool=%v", e, st, n, time.Since(t0).Round(time.Millisecond), f.n("a"), f.n("b"), started, tried, bad, fail, cool)
		// several concurrent requests
		f.mu.Lock()
		f.downs = map[string]int{}
		f.mu.Unlock()
		sts, _ := ziPlayN(s, 5, "a", 3*time.Second, "")
		t.Logf("   5 concurrent requests: %v; Downloads a=%d b=%d", sts, f.n("a"), f.n("b"))
	}
}

// S4: the playing request tolerates a pause (Stall 4 s); a seeking request that starts at the pause
// runs into the open limit (800 ms) with no growth and blames the source: playback is cut.
func TestZISeekPauseCutsPlayback(t *testing.T) {
	s, f, clk, down, inc := tsetup(t, "b")
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 4 * time.Second
	s.RescueWait = time.Second
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	stop := make(chan struct{})
	defer close(stop)
	ziFakeSeconds(clk, stop, 200*time.Millisecond, time.Second)
	data := zdata(zfile.Size)
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	ziAppend(inc, "a", data[:10000])
	clk.advance(10 * time.Second) // a was asked 10 s ago: the first-byte wait is over
	go func() {
		for i := 1; i < 5; i++ {
			ziAppend(inc, "a", data[i*10000:(i+1)*10000])
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(1800 * time.Millisecond) // a pause
		for i := 5; i < 10; i++ {
			ziAppend(inc, "a", data[i*10000:(i+1)*10000])
			time.Sleep(50 * time.Millisecond)
		}
		os.MkdirAll(filepath.Join(down, "Album"), 0o755)
		os.Rename(filepath.Join(inc, "a", "Album", "01 Song.flac"), filepath.Join(down, "Album", "01 Song.flac"))
	}()
	var wg sync.WaitGroup
	var st1, n1 int
	wg.Add(2)
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
		defer c()
		st1, n1 = zhplay(s, ctx, "a", "")
	}()
	go func() {
		defer wg.Done()
		time.Sleep(400 * time.Millisecond) // the pause has begun
		ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
		defer c()
		zhplay(s, ctx, "a", "bytes=99000-")
	}()
	wg.Wait()
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("playing request %d/%d failures=%d bad=%v cool=%v a=%d b=%d", st1, n1, fail, bad, cool, f.n("a"), f.n("b"))
	if st1 != 200 || n1 != int(zfile.Size) || len(bad) > 0 {
		t.Errorf("a source that paused 1.8 s (the playing request tolerates 4 s) was given up on by a seeking request: %d/%d bad=%v", st1, n1, bad)
	}
}

// S4b (sole source): the playing request tolerates a pause (Stall 4 s); a seeking request that starts at the pause
// runs into the open limit (800 ms) with no growth and blames the source: playback is cut.
func TestZISeekPauseSoleSource(t *testing.T) {
	s, f, clk, down, inc := tsetup(t)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 4 * time.Second
	s.RescueWait = time.Second
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	stop := make(chan struct{})
	defer close(stop)
	ziFakeSeconds(clk, stop, 200*time.Millisecond, time.Second)
	data := zdata(zfile.Size)
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	ziAppend(inc, "a", data[:10000])
	clk.advance(10 * time.Second) // a was asked 10 s ago: the first-byte wait is over
	go func() {
		for i := 1; i < 5; i++ {
			ziAppend(inc, "a", data[i*10000:(i+1)*10000])
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(1800 * time.Millisecond) // a pause
		for i := 5; i < 10; i++ {
			ziAppend(inc, "a", data[i*10000:(i+1)*10000])
			time.Sleep(50 * time.Millisecond)
		}
		os.MkdirAll(filepath.Join(down, "Album"), 0o755)
		os.Rename(filepath.Join(inc, "a", "Album", "01 Song.flac"), filepath.Join(down, "Album", "01 Song.flac"))
	}()
	var wg sync.WaitGroup
	var st1, n1 int
	wg.Add(2)
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
		defer c()
		st1, n1 = zhplay(s, ctx, "a", "")
	}()
	go func() {
		defer wg.Done()
		time.Sleep(400 * time.Millisecond) // the pause has begun
		ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
		defer c()
		zhplay(s, ctx, "a", "bytes=99000-")
	}()
	wg.Wait()
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("playing request %d/%d failures=%d bad=%v cool=%v a=%d b=%d", st1, n1, fail, bad, cool, f.n("a"), f.n("b"))
	if st1 != 200 || n1 != int(zfile.Size) || len(bad) > 0 {
		t.Errorf("a source that paused 1.8 s (the playing request tolerates 4 s) was given up on by a seeking request: %d/%d bad=%v", st1, n1, bad)
	}
}
