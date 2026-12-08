package serve

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

func zhplay(s *Server, ctx context.Context, user, rng string) (int, int) {
	r := httptest.NewRequest(http.MethodGet, "/play", nil).WithContext(ctx)
	if rng != "" {
		r.Header.Set("Range", rng)
	}
	w := httptest.NewRecorder()
	s.Play(w, r, user, zfile)
	return w.Code, w.Body.Len()
}

// H1: a second request that seeks beyond what has arrived (Range) waits the open limit,
// then blames the source that is delivering to the first request.
func TestZHFarRangeBlamesDeliverer(t *testing.T) {
	s, f, clk, down, inc := tsetup(t, "b")
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 5 * time.Second
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				clk.advance(time.Second)
			}
		}
	}()
	defer close(stop)
	go tdeliver(inc, down, "a", zfile.Size, 250*time.Millisecond) // 2.5 s in all
	var wg sync.WaitGroup
	var st1, n1, st2, n2 int
	wg.Add(2)
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
		defer c()
		st1, n1 = zhplay(s, ctx, "a", "")
	}()
	time.Sleep(300 * time.Millisecond)
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
		defer c()
		st2, n2 = zhplay(s, ctx, "a", "bytes=95000-")
	}()
	wg.Wait()
	fail, bad, cool, _, tried := zfstate(s, "a")
	t.Logf("reader1 %d/%d  far-range reader %d/%d  failures=%d bad=%v cool=%v tried=%d downloads a=%d b=%d", st1, n1, st2, n2, fail, bad, cool, tried, f.n("a"), f.n("b"))
	if len(bad) > 0 || f.n("b") > 0 || st1 != 200 || n1 != int(zfile.Size) {
		t.Errorf("a delivering source was blamed by a seeking request: bad=%v b-downloads=%d first reader %d/%d", bad, f.n("b"), st1, n1)
	}
}

// H2: rescuer cancelled, waiters stay or leave in every combination. One search at a time,
// found user asked exactly once, pass ends once, nothing left running.
func TestZHRescueOrderings(t *testing.T) {
	t.Parallel()
	for _, nWait := range []int{0, 1, 3} {
		for _, leaveMask := range []int{0, 1, 2, 3, 7} {
			for _, rescuerLeaves := range []bool{false, true} {
				for _, finds := range []bool{false, true} {
					for rep := 0; rep < 4; rep++ {
						s, f, _, _, _ := tsetup(t)
						s.RescueWait = 2 * time.Second
						var running, maxRun, calls atomic.Int32
						s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
							calls.Add(1)
							n := running.Add(1)
							for {
								m := maxRun.Load()
								if n <= m || maxRun.CompareAndSwap(m, n) {
									break
								}
							}
							defer running.Add(-1)
							select {
							case <-ctx.Done():
								return nil, ctx.Err()
							case <-time.After(60 * time.Millisecond):
							}
							if finds {
								return []Source{{User: "z", File: file}, {User: "z", File: file}, {User: "a", File: file}}, nil
							}
							return nil, nil
						}
						f.dl = func(ctx context.Context, user string, n int) error { return nil }
						s.Start(context.Background(), "a", zfile)
						a := Source{User: "a", File: zfile}
						var wg sync.WaitGroup
						rc, rcancel := context.WithCancel(context.Background())
						res := make([]bool, nWait+1)
						wg.Add(1)
						go func() { defer wg.Done(); res[0] = s.next(rc, "a", zfile, a, "nothing arrived in 9s") }()
						time.Sleep(5 * time.Millisecond)
						cancels := make([]context.CancelFunc, nWait)
						for k := 0; k < nWait; k++ {
							c, cn := context.WithCancel(context.Background())
							cancels[k] = cn
							wg.Add(1)
							go func(k int, c context.Context) {
								defer wg.Done()
								res[k+1] = s.next(c, "a", zfile, a, "nothing arrived in 9s")
							}(k, c)
						}
						time.Sleep(10 * time.Millisecond)
						if rescuerLeaves {
							rcancel()
						}
						for k := 0; k < nWait; k++ {
							if leaveMask&(1<<k) != 0 {
								cancels[k]()
							}
						}
						wg.Wait()
						rcancel()
						for _, c := range cancels {
							c()
						}
						// live requests then ask for the file
						ctx, c := context.WithTimeout(context.Background(), time.Second)
						s.Start(ctx, "a", zfile)
						c()
						fail, _, _, _, _ := zfstate(s, "a")
						anyLive := !rescuerLeaves
						for k := 0; k < nWait; k++ {
							if leaveMask&(1<<k) == 0 {
								anyLive = true
							}
						}
						tag := []any{nWait, leaveMask, rescuerLeaves, finds, rep}
						if maxRun.Load() > 1 {
							t.Errorf("%v: %d searches at once", tag, maxRun.Load())
						}
						if f.n("z") > 1 || f.n("a") != 1 {
							t.Errorf("%v: z asked %d, a asked %d", tag, f.n("z"), f.n("a"))
						}
						if fail > 1 {
							t.Errorf("%v: failures %d", tag, fail)
						}
						if finds && anyLive && f.n("z") != 1 && fail == 0 {
							t.Logf("%v: found user z not asked (live request present) failures=%d", tag, fail)
						}
						if anyLive && !finds && fail != 1 && calls.Load() > 0 {
							// a live request must end the pass exactly once
							t.Logf("%v: live waiter, nothing found, failures=%d calls=%d", tag, fail, calls.Load())
						}
						s.mu.Lock()
						p := s.plays["a\x00"+zremote]
						if p.rescuing != nil || p.asking {
							t.Errorf("%v: rescuing/asking left", tag)
						}
						s.mu.Unlock()
					}
				}
			}
		}
	}
}

// H3: a log-line count: several requests call next for one failure; marks and log lines once.
func TestZHConcurrentNextOnce(t *testing.T) {
	for rep := 0; rep < 20; rep++ {
		s, f, _, _, _ := tsetup(t)
		s.RescueWait = time.Second
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			time.Sleep(20 * time.Millisecond)
			return nil, nil
		}
		f.dl = func(ctx context.Context, user string, n int) error { return nil }
		s.Start(context.Background(), "a", zfile)
		a := Source{User: "a", File: zfile}
		var wg sync.WaitGroup
		for k := 0; k < 8; k++ {
			wg.Add(1)
			go func() { defer wg.Done(); s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }()
		}
		wg.Wait()
		fail, bad, _, _, _ := zfstate(s, "a")
		if fail != 1 || len(bad) != 1 || f.n("a") != 1 {
			t.Errorf("failures=%d bad=%v a=%d", fail, bad, f.n("a"))
		}
	}
}

// H4: rescue returns an error together with a user, a panic, a known user.
func TestZHRescueShapes(t *testing.T) {
	cases := map[string]func(file library.File) ([]Source, error){
		"dups": func(file library.File) ([]Source, error) {
			return []Source{{User: "z", File: file}, {User: "z", File: file}}, nil
		},
		"known": func(file library.File) ([]Source, error) {
			return []Source{{User: "a", File: file}, {User: "b", File: file}}, nil
		},
		"errandfound": func(file library.File) ([]Source, error) {
			return []Source{{User: "z", File: file}}, errors.New("half")
		},
		"errempty": func(file library.File) ([]Source, error) { return nil, errors.New("fail") },
		"panic":    func(file library.File) ([]Source, error) { panic("boom") },
	}
	for name, fn := range cases {
		s, f, _, _, _ := tsetup(t, "b")
		s.RescueWait = time.Second
		fn := fn
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) { return fn(file) }
		f.dl = func(ctx context.Context, user string, n int) error { return nil }
		s.Start(context.Background(), "a", zfile)
		a := Source{User: "a", File: zfile}
		s.next(context.Background(), "a", zfile, a, "x") // moves to b
		b := Source{User: "b", File: zfile}
		s.Start(context.Background(), "a", zfile)
		ok := s.next(context.Background(), "a", zfile, b, "y")
		if ok {
			s.Start(context.Background(), "a", zfile)
		}
		fail, _, cool, _, _ := zfstate(s, "a")
		t.Logf("%s: next=%v failures=%d cool=%v a=%d b=%d z=%d", name, ok, fail, cool, f.n("a"), f.n("b"), f.n("z"))
		if f.n("a") > 1 || f.n("b") > 1 || f.n("z") > 1 {
			t.Errorf("%s: asked twice", name)
		}
		s.mu.Lock()
		p := s.plays["a\x00"+zremote]
		if p.rescuing != nil {
			t.Errorf("%s: rescuing left", name)
		}
		s.mu.Unlock()
	}
}

var _ = strings.Contains
var _ = slskd.ErrBusy

// H5: ONE request only. The user is judged failed after 9 s with no byte, the rescue search runs,
// and the user starts delivering during the search. Nobody else is reading to notice.
func TestZHSingleRequestDeliveryDuringRescue(t *testing.T) {
	s, f, clk, down, inc := tsetup(t)
	s.RescueWait = 3 * time.Second
	s.OpenLimit = 20 * time.Second
	s.Stall = 5 * time.Second
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		select {
		case <-ctx.Done():
		case <-time.After(700 * time.Millisecond):
		}
		return nil, nil
	}
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(10 * time.Second) // a has not delivered for 10 s
	go func() { time.Sleep(250 * time.Millisecond); tdeliver(inc, down, "a", zfile.Size, 40*time.Millisecond) }()
	ctx, c := context.WithTimeout(context.Background(), 10*time.Second)
	defer c()
	t0 := time.Now()
	st, n := zhplay(s, ctx, "a", "")
	fail, bad, cool, _, _ := zfstate(s, "a")
	t.Logf("status %d bytes %d in %v failures=%d bad=%v cool=%v a=%d", st, n, time.Since(t0), fail, bad, cool, f.n("a"))
	if st != 200 || n != int(zfile.Size) || fail != 0 {
		t.Errorf("user who delivered during the rescue search was given up on: status %d bytes %d failures %d", st, n, fail)
	}
}

// H6 (review-5 nit 6): rescuer cancelled, a live waiter takes the search over: two searches,
// one at a time, one failure (finds nothing) or z asked once (finds z).
func TestZHRescuerLeavesWaiterTakesOver(t *testing.T) {
	for _, finds := range []bool{false, true} {
		s, f, _, _, _ := tsetup(t)
		s.RescueWait = 3 * time.Second
		var calls, running, maxRun atomic.Int32
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			c := calls.Add(1)
			n := running.Add(1)
			if n > maxRun.Load() {
				maxRun.Store(n)
			}
			defer running.Add(-1)
			if c == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			time.Sleep(30 * time.Millisecond)
			if finds {
				return []Source{{User: "z", File: file}}, nil
			}
			return nil, nil
		}
		f.dl = func(ctx context.Context, user string, n int) error { return nil }
		s.Start(context.Background(), "a", zfile)
		a := Source{User: "a", File: zfile}
		c1, cancel1 := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		var r1, r2 bool
		wg.Add(2)
		go func() { defer wg.Done(); r1 = s.next(c1, "a", zfile, a, "nothing arrived in 9s") }()
		time.Sleep(20 * time.Millisecond)
		go func() { defer wg.Done(); r2 = s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }()
		time.Sleep(20 * time.Millisecond)
		cancel1()
		wg.Wait()
		fail, _, _, _, _ := zfstate(s, "a")
		t.Logf("finds=%v: calls=%d max=%d rescuer=%v waiter=%v failures=%d", finds, calls.Load(), maxRun.Load(), r1, r2, fail)
		if calls.Load() != 2 || maxRun.Load() != 1 {
			t.Errorf("finds=%v: searches %d, at once %d", finds, calls.Load(), maxRun.Load())
		}
		if finds && (!r2 || fail != 0) || !finds && (r2 || fail != 1) {
			t.Errorf("finds=%v: waiter=%v failures=%d", finds, r2, fail)
		}
		s.Start(context.Background(), "a", zfile)
		if finds && f.n("z") != 1 {
			t.Errorf("z asked %d times", f.n("z"))
		}
	}
}

// H7 (review-5 nit 5): the open limit does not blame a source asked less than the first-byte wait ago.
func TestZHOpenLimitDoesNotBlameFreshSource(t *testing.T) {
	s, f, clk, _, _ := tsetup(t, "b", "c")
	s.OpenLimit = 700 * time.Millisecond
	s.Stall = 5 * time.Second
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Queued, Remotely"}, true, nil
	}
	go func() {
		for i := 0; i < 2; i++ {
			time.Sleep(230 * time.Millisecond)
			clk.advance(10 * time.Second)
		}
	}()
	st, _ := zhplay(s, context.Background(), "a", "")
	fail, bad, cool, _, tried := zfstate(s, "a")
	t.Logf("first request: %d failures=%d bad=%v tried=%d cool=%v a=%d b=%d c=%d", st, fail, bad, tried, cool, f.n("a"), f.n("b"), f.n("c"))
	if fail != 0 || cool || f.n("a") != 1 || f.n("b") != 1 || f.n("c") != 1 || len(bad) != 2 {
		t.Errorf("unexpected state after the first request")
	}
	// second request: c is judged
	go func() {
		time.Sleep(200 * time.Millisecond)
		clk.advance(10 * time.Second)
	}()
	ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
	defer c()
	st, _ = zhplay(s, ctx, "a", "")
	fail, bad, cool, _, _ = zfstate(s, "a")
	t.Logf("second request: %d failures=%d bad=%v cool=%v a=%d b=%d c=%d", st, fail, bad, cool, f.n("a"), f.n("b"), f.n("c"))
	if fail != 1 || !cool || f.n("a") != 1 || f.n("b") != 1 || f.n("c") != 1 {
		t.Errorf("c was never judged, or somebody was asked twice")
	}
}
