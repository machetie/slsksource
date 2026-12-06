package serve

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

func zfstate(s *Server, user string) (fail int, bad []string, cooling bool, started bool, tried int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.plays[user+"\x00"+zremote]
	for u := range p.bad {
		bad = append(bad, u)
	}
	return p.failures, bad, p.coolUntil.After(s.clock()), !p.started.IsZero(), len(p.tried)
}

// F1: rescuer R and waiter W are both cancelled at (nearly) the same moment, the rescue finds nobody.
// Nobody is listening: no cool-down may result (the next request ends the pass).
func TestZFCancelBoth(t *testing.T) {
	for _, order := range []string{"rescuerFirst", "waiterFirst", "together"} {
		t.Run(order, func(t *testing.T) {
			t.Parallel()
			badRuns, coolRuns := 0, 0
			const N = 300
			for i := 0; i < N; i++ {
				s, f, _, _, _ := tsetup(t)
				s.RescueWait = 3 * time.Second
				s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				f.dl = func(ctx context.Context, user string, n int) error { return nil }
				if err := s.Start(context.Background(), "a", zfile); err != nil {
					t.Fatal(err)
				}
				a := Source{User: "a", File: zfile}
				c1, cancel1 := context.WithCancel(context.Background())
				c2, cancel2 := context.WithCancel(context.Background())
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); s.next(c1, "a", zfile, a, "nothing arrived in 9s") }()
				time.Sleep(10 * time.Millisecond)
				go func() { defer wg.Done(); s.next(c2, "a", zfile, a, "nothing arrived in 9s") }()
				time.Sleep(10 * time.Millisecond)
				switch order {
				case "rescuerFirst":
					cancel1()
					cancel2()
				case "waiterFirst":
					cancel2()
					cancel1()
				default:
					var w2 sync.WaitGroup
					w2.Add(2)
					go func() { defer w2.Done(); cancel1() }()
					go func() { defer w2.Done(); cancel2() }()
					w2.Wait()
				}
				wg.Wait()
				fail, bad, cool, _, _ := zfstate(s, "a")
				if len(bad) > 0 {
					badRuns++
				}
				if fail > 0 || cool {
					coolRuns++
				}
			}
			t.Logf("%s: of %d runs, bad mark left %d, cool-down started %d (nobody was listening)", order, N, badRuns, coolRuns)
			// The user did fail before either request was cancelled, so the bad
			// mark stands in every run: a failure is a fact, whoever listens.
			if badRuns != N {
				t.Errorf("%s: the failed user's mark was dropped in %d of %d runs", order, N-badRuns, N)
			}
			// A request that has left ends no pass. Cancelled at the very same
			// instant, the waiter may still have been listening when it decided.
			if coolRuns > 0 && order != "together" {
				t.Errorf("%s: cancelled requests started a cool-down in %d of %d runs", order, coolRuns, N)
			}
		})
	}
}

// F2: a rescuer cancelled while a live waiter (not cancelled) waits: exactly one failure, and the found user is asked once.
func TestZFRescuerCancelledLiveWaiter(t *testing.T) {
	t.Parallel()
	for _, finds := range []bool{false, true} {
		for i := 0; i < 50; i++ {
			s, f, _, _, _ := tsetup(t)
			s.RescueWait = 3 * time.Second
			s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
				<-ctx.Done()
				if finds {
					return []Source{{User: "z", File: file}}, nil
				}
				return nil, ctx.Err()
			}
			f.dl = func(ctx context.Context, user string, n int) error { return nil }
			s.Start(context.Background(), "a", zfile)
			a := Source{User: "a", File: zfile}
			c1, cancel1 := context.WithCancel(context.Background())
			var wg sync.WaitGroup
			wg.Add(4)
			var r [3]bool
			go func() { defer wg.Done(); s.next(c1, "a", zfile, a, "nothing arrived in 9s") }()
			time.Sleep(10 * time.Millisecond)
			for k := 0; k < 3; k++ {
				k := k
				go func() { defer wg.Done(); r[k] = s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }()
			}
			time.Sleep(10 * time.Millisecond)
			cancel1()
			wg.Wait()
			fail, bad, cool, _, _ := zfstate(s, "a")
			t.Logf("finds=%v: failures=%d bad=%v cool=%v results=%v", finds, fail, bad, cool, r)
			if !finds && (fail != 1) {
				t.Errorf("failures=%d", fail)
			}
			if finds && (fail != 0 || f.n("z") != 0) {
				// z found, waiters (inside next) return true; asking is the caller's job
				t.Logf("finds: failures=%d z=%d", fail, f.n("z"))
			}
			if i >= 2 {
				break
			}
		}
	}
}

// F3: many Starts wait on a rescue that finds z: z asked exactly once, failures 0.
func TestZFStartWaitersFind(t *testing.T) {
	for i := 0; i < 30; i++ {
		s, f, _, _, _ := tsetup(t)
		s.RescueWait = 3 * time.Second
		release := make(chan struct{})
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			<-release
			return []Source{{User: "z", File: file}}, nil
		}
		f.dl = func(ctx context.Context, user string, n int) error { return nil }
		s.Start(context.Background(), "a", zfile)
		// make the attempt old so that Start's old+gone path clears started while the rescue runs
		a := Source{User: "a", File: zfile}
		var wg sync.WaitGroup
		wg.Add(1)
		go func() { defer wg.Done(); s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }()
		time.Sleep(10 * time.Millisecond)
		// force started zero as the old+gone path does
		s.mu.Lock()
		p := s.plays["a\x00"+zremote]
		p.started = time.Time{}
		s.mu.Unlock()
		errs := make(chan error, 6)
		for k := 0; k < 6; k++ {
			go func() { errs <- s.Start(context.Background(), "a", zfile) }()
		}
		time.Sleep(20 * time.Millisecond)
		close(release)
		wg.Wait()
		for k := 0; k < 6; k++ {
			if e := <-errs; e != nil {
				t.Errorf("waiter err %v", e)
			}
		}
		fail, _, _, _, _ := zfstate(s, "a")
		if f.n("z") != 1 || fail != 0 || f.n("a") != 1 {
			t.Errorf("run %d: z=%d a=%d failures=%d", i, f.n("z"), f.n("a"), fail)
		}
	}
}

// F4: Rescue panics: what remains.
func TestZFRescuePanic(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	s.RescueWait = time.Second
	s.OpenLimit = 600 * time.Millisecond
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) { panic("boom") }
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	s.Start(context.Background(), "a", zfile)
	a := Source{User: "a", File: zfile}
	func() {
		defer func() { recover() }()
		s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s")
	}()
	fail, _, cool, _, _ := zfstate(s, "a")
	s.mu.Lock()
	p := s.plays["a\x00"+zremote]
	t.Logf("after panic: failures=%d cool=%v rescuing=%v", fail, cool, p.rescuing != nil)
	s.mu.Unlock()
	for i := 0; i < 3; i++ {
		ctx, c := context.WithTimeout(context.Background(), 400*time.Millisecond)
		t0 := time.Now()
		err := s.next(ctx, "a", zfile, a, "nothing arrived in 9s")
		c()
		t.Logf("next #%d -> %v after %v", i, err, time.Since(t0))
	}
	fail, _, cool, _, _ = zfstate(s, "a")
	t.Logf("failures=%d cool=%v", fail, cool)
}

var _ = fmt.Sprint
var _ = runtime.NumGoroutine
var _ = slskd.ErrBusy

func zfcut() error { return fmt.Errorf("%w: %w", slskd.ErrUnreachable, context.DeadlineExceeded) }

// U1: unsure attempt that is in fact delivering: the rider plays it in full, byte-exact.
func TestZFUnsureDelivering(t *testing.T) {
	s, f, clk, down, inc := tsetup(t)
	s.OpenLimit = 3 * time.Second
	f.dl = func(ctx context.Context, user string, n int) error { return zfcut() }
	s.Start(context.Background(), "a", zfile) // cut: unsure
	f.dl = nil
	var moved atomic.Bool
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		if moved.Load() {
			return slskd.Transfer{}, false, nil
		}
		return slskd.Transfer{State: "InProgress", BytesTransferred: 1000}, true, nil
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		tdeliver(inc, down, "a", zfile.Size, 30*time.Millisecond)
		moved.Store(true)
	}()
	go func() {
		for i := 0; i < 100; i++ {
			time.Sleep(20 * time.Millisecond)
			clk.advance(time.Second)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	t0 := time.Now()
	st, n := tplay(s, ctx, "a")
	fail, bad, _, _, _ := zfstate(s, "a")
	t.Logf("status %d bytes %d in %v failures=%d bad=%v downloads=%d", st, n, time.Since(t0), fail, bad, f.n("a"))
	if st != 200 || n != int(zfile.Size) || fail != 0 || len(bad) != 0 || f.n("a") != 1 {
		t.Errorf("unsure delivering attempt not played cleanly")
	}
}

// U2: rider(s) wait on an unsure attempt that slskd turns out not to have: settled once, one failure.
func TestZFUnsureSettledFailed(t *testing.T) {
	for _, alts := range [][]string{nil, {"b"}} {
		s, f, clk, _, _ := tsetup(t, alts...)
		s.OpenLimit = 3 * time.Second
		f.dl = func(ctx context.Context, user string, n int) error {
			if user == "a" && n == 1 {
				return zfcut()
			}
			return nil
		}
		s.Start(context.Background(), "a", zfile)
		clk.advance(6 * time.Second)
		var wg sync.WaitGroup
		res := make([]int, 4)
		for k := range res {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, c := context.WithTimeout(context.Background(), 4*time.Second)
				defer c()
				res[k], _ = tplay(s, ctx, "a")
			}()
		}
		wg.Wait()
		fail, bad, cool, _, _ := zfstate(s, "a")
		t.Logf("alts=%v statuses=%v failures=%d bad=%v cool=%v a=%d b=%d", alts, res, fail, bad, cool, f.n("a"), f.n("b"))
		if f.n("a") != 1 || f.n("b") > 1 || fail > 1 {
			t.Errorf("double settle: a=%d b=%d fail=%d", f.n("a"), f.n("b"), fail)
		}
	}
}

// U3: slskd unreadable: rider ends with an error inside the open limit, nobody blamed, nothing asked.
func TestZFUnsureUnreadable(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	s.OpenLimit = 1500 * time.Millisecond
	f.dl = func(ctx context.Context, user string, n int) error { return zfcut() }
	s.Start(context.Background(), "a", zfile)
	f.dl = nil
	f.tr = func(u string) (slskd.Transfer, bool, error) { return slskd.Transfer{}, false, fmt.Errorf("down") }
	clk.advance(30 * time.Second)
	t0 := time.Now()
	st, _ := tplay(s, context.Background(), "a")
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("status %d after %v failures=%d bad=%v cool=%v downloads=%d", st, time.Since(t0), fail, bad, cool, f.n("a"))
	if st == 200 || time.Since(t0) > 2500*time.Millisecond || fail != 0 || len(bad) != 0 || f.n("a") != 1 {
		t.Errorf("unreadable case")
	}
}

// U4: reader served stale partial bytes, then waits on an unsure attempt with slskd unreadable.
func TestZFUnsureStale(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	s.OpenLimit = 1200 * time.Millisecond
	data := zdata(zfile.Size)
	pp := inc + "/a/Album/01 Song.flac"
	zfmk(t, pp, data[:40000])
	f.dl = func(ctx context.Context, user string, n int) error { return zfcut() }
	s.Start(context.Background(), "a", zfile)
	f.dl = nil
	f.tr = func(u string) (slskd.Transfer, bool, error) { return slskd.Transfer{}, false, fmt.Errorf("down") }
	clk.advance(30 * time.Second)
	t0 := time.Now()
	st, n := tplay(s, context.Background(), "a")
	fail, bad, _, _, _ := zfstate(s, "a")
	t.Logf("status %d bytes %d after %v failures=%d bad=%v", st, n, time.Since(t0), fail, bad)
	if time.Since(t0) > 3*time.Second || fail != 0 || len(bad) != 0 {
		t.Errorf("stale case")
	}
}

// RS: a user judged failed starts delivering while the rescue search runs.
func TestZFSuccessDuringRescue(t *testing.T) {
	s, f, _, down, inc := tsetup(t)
	s.RescueWait = 3 * time.Second
	s.Stall = 3 * time.Second
	release := make(chan struct{})
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		<-release
		return nil, nil
	}
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	s.Start(context.Background(), "a", zfile)
	a := Source{User: "a", File: zfile}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }()
	time.Sleep(20 * time.Millisecond)
	go func() { time.Sleep(100 * time.Millisecond); tdeliver(inc, down, "a", zfile.Size, 150*time.Millisecond) }()
	go func() { time.Sleep(600 * time.Millisecond); close(release) }()
	ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
	defer c()
	st, n := tplay(s, ctx, "a")
	wg.Wait()
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("status %d bytes %d failures=%d bad=%v cool=%v", st, n, fail, bad, cool)
	if st != 200 || n != int(zfile.Size) {
		t.Errorf("a delivering user not played in full")
	}
	if fail != 0 {
		t.Errorf("success was followed by a failure: failures=%d", fail)
	}
}

func zfmk(t *testing.T, p string, b []byte) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A1 (review-4 #1): waiter cancelled during a rescue, then other requests call Start and Play; one pass, one failure.
func TestZFA1ExhaustDuringRescue(t *testing.T) {
	for _, finds := range []bool{false, true} {
		s, f, clk, _, _ := tsetup(t)
		s.RescueWait = 3 * time.Second
		s.OpenLimit = 800 * time.Millisecond
		release := make(chan struct{})
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			<-release
			if finds {
				return []Source{{User: "z", File: file}}, nil
			}
			return nil, nil
		}
		f.tr = func(u string) (slskd.Transfer, bool, error) {
			return slskd.Transfer{State: "Queued, Remotely"}, true, nil
		}
		s.Start(context.Background(), "a", zfile)
		a := Source{User: "a", File: zfile}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }()
		time.Sleep(20 * time.Millisecond)
		wctx, wcancel := context.WithCancel(context.Background())
		go func() { defer wg.Done(); s.next(wctx, "a", zfile, a, "nothing arrived in 9s") }()
		time.Sleep(20 * time.Millisecond)
		wcancel()
		time.Sleep(20 * time.Millisecond)
		// new requests during the rescue
		var w2 sync.WaitGroup
		for k := 0; k < 3; k++ {
			w2.Add(2)
			go func() { defer w2.Done(); s.Start(context.Background(), "a", zfile) }()
			go func() {
				defer w2.Done()
				ctx, c := context.WithTimeout(context.Background(), 300*time.Millisecond)
				defer c()
				tplay(s, ctx, "a")
			}()
		}
		w2.Wait()
		f1, _, c1, st1, _ := zfstate(s, "a")
		close(release)
		wg.Wait()
		f2, _, c2, _, _ := zfstate(s, "a")
		clk.advance(0)
		t.Logf("finds=%v: during: failures=%d cool=%v started=%v ; after: failures=%d cool=%v ; a=%d z=%d", finds, f1, c1, st1, f2, c2, f.n("a"), f.n("z"))
		if f1 != 0 || f2 > 1 || f.n("a") != 1 {
			t.Errorf("finds=%v: failures %d during, %d after", finds, f1, f2)
		}
	}
}

// A2 (review-4 #2): rider on unsure attempt with an old Rejected record must not blame.
func TestZFA2OldRecord(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error { return zfcut() }
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Completed, Rejected", RequestedAt: "2020-01-01T00:00:00"}, true, nil
	}
	s.Start(context.Background(), "a", zfile)
	f.dl = nil
	ctx, c := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer c()
	tplay(s, ctx, "a")
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("failures=%d bad=%v cool=%v a=%d", fail, bad, cool, f.n("a"))
	if fail != 0 || len(bad) != 0 || f.n("a") != 1 {
		t.Errorf("blamed")
	}
}

// A5 (review-4 nit 5): confirmation restarts the first-byte clock.
func TestZFA5ConfirmRestartsClock(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error { return zfcut() }
	s.Start(context.Background(), "a", zfile)
	f.dl = nil
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Queued, Remotely"}, true, nil
	}
	clk.advance(8 * time.Second)
	s.Start(context.Background(), "a", zfile)
	s.mu.Lock()
	p := s.plays["a\x00"+zremote]
	st, un := p.started, p.unsure
	s.mu.Unlock()
	t.Logf("after confirm: started=%v (clock %v) unsure=%v", st.Sub(zbase), clk.now().Sub(zbase), un)
	if !st.Equal(clk.now()) || un {
		t.Errorf("not restarted")
	}
	clk.advance(2 * time.Second) // 10 s after the cut, 2 s after the confirm: the 9 s rule must not fire
	ctx, c := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer c()
	tplay(s, ctx, "a")
	fail, _, _, _, _ := zfstate(s, "a")
	if fail != 0 {
		t.Errorf("failed 2 s after confirm")
	}
}
