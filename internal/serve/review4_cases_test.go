package serve

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

func zeplay(s *Server, user string) *play {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plays[user+"\x00"+zremote]
}

// ---- review-3 findings, own formulations ----

// F1: own failure of the asker, a rider on the same attempt must not blame the user.
func TestZE1OwnFailureRider(t *testing.T) {
	for _, kind := range []string{"unreach", "busy"} {
		s, f, _, _, _ := tsetup(t)
		s.OpenLimit = 600 * time.Millisecond
		s.BusyWait = 10 * time.Millisecond
		f.dl = func(ctx context.Context, user string, n int) error {
			time.Sleep(80 * time.Millisecond)
			if kind == "busy" {
				return slskd.ErrBusy
			}
			return fmt.Errorf("%w: refused", slskd.ErrUnreachable)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); s.Start(context.Background(), "a", zfile) }()
		time.Sleep(20 * time.Millisecond)
		var st int
		var took time.Duration
		go func() {
			defer wg.Done()
			t0 := time.Now()
			st, _ = tplay(s, context.Background(), "a")
			took = time.Since(t0)
		}()
		wg.Wait()
		p := zeplay(s, "a")
		s.mu.Lock()
		t.Logf("%s: rider status %d after %v; failures=%d bad=%v tried=%v downloads=%d", kind, st, took, p.failures, p.bad, p.tried, f.n("a"))
		if p.failures != 0 || len(p.bad) != 0 {
			t.Errorf("%s: user blamed for slskd's own failure", kind)
		}
		s.mu.Unlock()
		if st == 200 || took > s.OpenLimit+300*time.Millisecond {
			t.Errorf("%s: status %d took %v", kind, st, took)
		}
	}
}

// F2a: busy then cancelled: next request asks again.
func TestZE2aBusyThenCancel(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error { return slskd.ErrBusy }
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	err := s.Start(ctx, "a", zfile)
	cancel()
	p := zeplay(s, "a")
	s.mu.Lock()
	z := p.started.IsZero()
	s.mu.Unlock()
	t.Logf("err=%v startedZero=%v n=%d", err, z, f.n("a"))
	f.dl = nil
	clk.advance(time.Second)
	if err := s.Start(context.Background(), "a", zfile); err != nil || f.n("a") != 2 {
		t.Errorf("err=%v downloads=%d", err, f.n("a"))
	}
}

// F2b: cut in flight and no record: settled at 5 s; with 2 sources the next is asked; with one the file cools once.
func TestZE2bCutSettle(t *testing.T) {
	for _, alts := range [][]string{nil, {"b"}} {
		s, f, clk, _, _ := tsetup(t, alts...)
		f.dl = func(ctx context.Context, user string, n int) error {
			if user == "a" && n == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		s.Start(ctx, "a", zfile)
		cancel()
		clk.advance(2 * time.Second)
		s.Start(context.Background(), "a", zfile)
		if f.n("b") != 0 || f.n("a") != 1 {
			t.Errorf("alts %v: asked too early a=%d b=%d", alts, f.n("a"), f.n("b"))
		}
		clk.advance(4 * time.Second)
		err := s.Start(context.Background(), "a", zfile)
		p := zeplay(s, "a")
		s.mu.Lock()
		t.Logf("alts %v: settle err=%v a=%d b=%d failures=%d tried=%v", alts, err, f.n("a"), f.n("b"), p.failures, p.tried)
		fl := p.failures
		s.mu.Unlock()
		if len(alts) == 0 {
			if fl != 1 || f.n("a") != 1 {
				t.Errorf("one source: failures %d a=%d", fl, f.n("a"))
			}
			clk.advance(61 * time.Second)
			s.Start(context.Background(), "a", zfile)
			if f.n("a") != 2 {
				t.Errorf("after cool-down a=%d", f.n("a"))
			}
		} else if f.n("b") != 1 || f.n("a") != 1 || fl != 0 {
			t.Errorf("two sources: a=%d b=%d failures=%d", f.n("a"), f.n("b"), fl)
		}
	}
}

// F3 slow ask.
func TestZE3SlowAsk(t *testing.T) {
	s, f, clk, down, inc := tsetup(t, "b")
	f.dl = func(ctx context.Context, user string, n int) error {
		if user == "a" {
			clk.advance(12 * time.Second)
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
	if f.n("b") != 0 || st != 200 || n != int(zfile.Size) {
		t.Errorf("st %d n %d a=%d b=%d", st, n, f.n("a"), f.n("b"))
	}
}

// F4 long transfers.
func TestZE4Long(t *testing.T) {
	for _, c := range []struct {
		name  string
		tr    slskd.Transfer
		ok    bool
		wantN int
	}{
		{"inprogress", slskd.Transfer{State: "InProgress", BytesTransferred: 40000}, true, 1},
		{"queued remotely", slskd.Transfer{State: "Queued, Remotely"}, true, 1},
		{"requested", slskd.Transfer{State: "Requested"}, true, 1},
		{"gone", slskd.Transfer{}, false, 2},
		{"completed errored", slskd.Transfer{State: "Completed, Errored"}, true, 2},
	} {
		s, f, clk, _, _ := tsetup(t)
		if err := s.Start(context.Background(), "a", zfile); err != nil {
			t.Fatal(err)
		}
		f.tr = func(u string) (slskd.Transfer, bool, error) { return c.tr, c.ok, nil }
		clk.advance(11 * time.Minute)
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); s.Start(context.Background(), "a", zfile) }()
		}
		wg.Wait()
		if f.n("a") != c.wantN {
			t.Errorf("%s: downloads %d want %d", c.name, f.n("a"), c.wantN)
		}
	}
}

// F5 cancelled waiter race, jittered.
func TestZE5WaiterCancel(t *testing.T) {
	t.Parallel()
	double, blamed := 0, 0
	const runs = 500
	for i := 0; i < runs; i++ {
		s, f, _, _, _ := tsetup(t)
		s.RescueWait = time.Second
		wctx, wcancel := context.WithCancel(context.Background())
		release := make(chan struct{})
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			<-release
			return []Source{{User: "z", File: file}}, nil
		}
		f.dl = func(ctx context.Context, user string, n int) error {
			if user == "a" {
				return errors.New("refused")
			}
			time.Sleep(time.Duration(rand.Intn(8)) * time.Millisecond)
			return nil
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); s.Start(context.Background(), "a", zfile) }()
		time.Sleep(3 * time.Millisecond)
		go func() { defer wg.Done(); s.next(wctx, "a", zfile, Source{User: "a", File: zfile}, "waiter") }()
		time.Sleep(3 * time.Millisecond)
		if i%2 == 0 {
			close(release)
			wcancel()
		} else {
			wcancel()
			close(release)
		}
		wg.Wait()
		time.Sleep(time.Duration(i%4) * time.Millisecond)
		var w2 sync.WaitGroup
		for k := 0; k < 3; k++ {
			w2.Add(1)
			go func() { defer w2.Done(); s.Start(context.Background(), "a", zfile) }()
		}
		w2.Wait()
		if f.n("z") > 1 {
			double++
		}
		p := zeplay(s, "a")
		s.mu.Lock()
		if _, b := p.bad["z"]; b {
			blamed++
		}
		s.mu.Unlock()
	}
	t.Logf("z twice %d/%d, z blamed %d", double, runs, blamed)
	if double > 0 {
		t.Errorf("z asked twice in %d runs", double)
	}
}

// F6 panic.
func TestZE6Panic(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error {
		if n == 1 {
			panic("boom")
		}
		return nil
	}
	func() { defer func() { recover() }(); s.Start(context.Background(), "a", zfile) }()
	p := zeplay(s, "a")
	s.mu.Lock()
	if p.asking || !p.started.IsZero() {
		t.Errorf("asking=%v started=%v", p.asking, p.started)
	}
	s.mu.Unlock()
	if err := s.Start(context.Background(), "a", zfile); err != nil || f.n("a") != 2 {
		t.Errorf("err %v n %d", err, f.n("a"))
	}
}

// ---- new paths ----

// B1: a cancelled waiter zeroes started during a rescue; another request's Start (the none-branch of a reader) then exhausts
// the file while the rescue still runs, and the rescuer exhausts again.
func TestZEB1ExhaustDuringRescue(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	s.RescueWait = 3 * time.Second
	release := make(chan struct{})
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil // finds nothing
	}
	f.dl = func(ctx context.Context, user string, n int) error { return nil }
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	a := Source{User: "a", File: zfile}
	go func() { defer wg.Done(); s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }() // R1 rescuer
	time.Sleep(30 * time.Millisecond)
	wctx, wcancel := context.WithCancel(context.Background())
	go func() { defer wg.Done(); s.next(wctx, "a", zfile, a, "nothing arrived in 9s") }() // W waits
	time.Sleep(30 * time.Millisecond)
	wcancel()
	time.Sleep(30 * time.Millisecond)
	// reader R3 (copyGrowing none-branch, or a new /play) calls Start while the rescue runs
	err := s.Start(context.Background(), "a", zfile)
	p := zeplay(s, "a")
	s.mu.Lock()
	t.Logf("Start during rescue: %v ; failures=%d cool=%v rescuing=%v downloads=%d", err, p.failures, p.coolUntil.Sub(zbase) > 0, p.rescuing != nil, f.n("a"))
	f1 := p.failures
	s.mu.Unlock()
	close(release)
	wg.Wait()
	s.mu.Lock()
	t.Logf("after rescue: failures=%d", p.failures)
	f2 := p.failures
	s.mu.Unlock()
	if f1 != 0 {
		t.Errorf("cooled (failures=%d) while the rescue search was still running", f1)
	}
	if f2 > 1 {
		t.Errorf("one pass, one Download, failures=%d", f2)
	}
}

// B1b: the same with a real reader in copyGrowing.
func TestZEB1bReaderExhaustDuringRescue(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	s.RescueWait = 3 * time.Second
	s.OpenLimit = 4 * time.Second
	release := make(chan struct{})
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil
	}
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Queued, Remotely"}, true, nil
	}
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
	defer rcancel()
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); tplay(s, rctx, "a") }() // reader
	time.Sleep(50 * time.Millisecond)
	a := Source{User: "a", File: zfile}
	go func() { defer wg.Done(); s.next(context.Background(), "a", zfile, a, "stalled") }()
	time.Sleep(30 * time.Millisecond)
	wctx, wcancel := context.WithCancel(context.Background())
	go func() { defer wg.Done(); s.next(wctx, "a", zfile, a, "stalled") }()
	time.Sleep(30 * time.Millisecond)
	wcancel()
	time.Sleep(300 * time.Millisecond)
	p := zeplay(s, "a")
	s.mu.Lock()
	t.Logf("with a reader polling during the rescue: failures=%d rescuing=%v", p.failures, p.rescuing != nil)
	f1 := p.failures
	s.mu.Unlock()
	close(release)
	wg.Wait()
	s.mu.Lock()
	f2 := p.failures
	t.Logf("after: failures=%d downloads=%d", f2, f.n("a"))
	s.mu.Unlock()
	if f1 != 0 || f2 > 1 {
		t.Errorf("failures %d while rescuing, %d after", f1, f2)
	}
}

// B2: two (or many) Starts settling the same unsure attempt.
func TestZEB2DoubleSettle(t *testing.T) {
	t.Parallel()
	for _, alts := range [][]string{nil, {"b"}, {"b", "c"}} {
		bad := 0
		for run := 0; run < 150; run++ {
			s, f, clk, _, _ := tsetup(t, alts...)
			f.dl = func(ctx context.Context, user string, n int) error {
				if user == "a" {
					<-ctx.Done()
					return ctx.Err()
				}
				time.Sleep(3 * time.Millisecond)
				return nil
			}
			f.trc = func(ctx context.Context, user string) (slskd.Transfer, bool, error) {
				time.Sleep(time.Duration(rand.Intn(6)) * time.Millisecond)
				return slskd.Transfer{}, false, nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			s.Start(ctx, "a", zfile)
			cancel()
			clk.advance(6 * time.Second)
			var wg sync.WaitGroup
			for k := 0; k < 4; k++ {
				wg.Add(1)
				go func() { defer wg.Done(); s.Start(context.Background(), "a", zfile) }()
			}
			wg.Wait()
			p := zeplay(s, "a")
			s.mu.Lock()
			fl := p.failures
			s.mu.Unlock()
			maxFail := 0
			if len(alts) == 0 {
				maxFail = 1
			}
			if f.n("a") != 1 || f.n("b") > 1 || f.n("c") > 1 || fl > maxFail {
				bad++
				if bad < 4 {
					t.Logf("alts %v run %d: a=%d b=%d c=%d failures=%d", alts, run, f.n("a"), f.n("b"), f.n("c"), fl)
				}
			}
		}
		if bad > 0 {
			t.Errorf("alts %v: %d of 150 runs wrong", alts, bad)
		}
	}
}

// B3: the unsure attempt with an old terminal record: one cool-down per real ask, no loop.
func TestZEB3OldTerminalRecord(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error { <-ctx.Done(); return ctx.Err() }
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Completed, Succeeded", BytesTransferred: zfile.Size}, true, nil
	}
	for cycle := 1; cycle <= 8; cycle++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		s.Start(ctx, "a", zfile)
		cancel()
		for k := 0; k < 30; k++ { // lots of requests during and after the settle
			clk.advance(2 * time.Second)
			s.Start(context.Background(), "a", zfile)
		}
		p := zeplay(s, "a")
		s.mu.Lock()
		fl := p.failures
		s.mu.Unlock()
		if f.n("a") != cycle {
			t.Errorf("cycle %d: downloads %d", cycle, f.n("a"))
		}
		if fl != cycle {
			t.Errorf("cycle %d: failures %d", cycle, fl)
		}
		clk.advance(11 * time.Minute)
	}
}

// B4: unsure but delivering / queued: confirmed, never asked again.
func TestZEB4UnsureDelivering(t *testing.T) {
	for _, st := range []slskd.Transfer{{State: "InProgress", BytesTransferred: 100}, {State: "Queued, Remotely"}, {State: "Requested"}, {State: "Initializing"}} {
		s, f, clk, _, _ := tsetup(t)
		f.dl = func(ctx context.Context, user string, n int) error { <-ctx.Done(); return ctx.Err() }
		f.tr = func(u string) (slskd.Transfer, bool, error) { return st, true, nil }
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		s.Start(ctx, "a", zfile)
		cancel()
		for k := 0; k < 100; k++ {
			clk.advance(5 * time.Second)
			if err := s.Start(context.Background(), "a", zfile); err != nil {
				t.Errorf("%v: %v", st.State, err)
			}
		}
		p := zeplay(s, "a")
		s.mu.Lock()
		if f.n("a") != 1 || p.failures != 0 || len(p.bad) != 0 || p.unsure {
			t.Errorf("%s: downloads %d failures %d bad %v unsure %v", st.State, f.n("a"), p.failures, p.bad, p.unsure)
		}
		s.mu.Unlock()
	}
}

// B5: unsure, slskd unreadable: Start learns nothing. A rider reader at 9 s?
func TestZEB5UnsureUnreadable(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error {
		return fmt.Errorf("%w: %w", slskd.ErrUnreachable, context.DeadlineExceeded) // client timeout
	}
	f.tr = func(u string) (slskd.Transfer, bool, error) { return slskd.Transfer{}, false, errors.New("slskd hung") }
	err := s.Start(context.Background(), "a", zfile)
	p := zeplay(s, "a")
	s.mu.Lock()
	t.Logf("Start err=%v unsure=%v started zero=%v", err, p.unsure, p.started.IsZero())
	s.mu.Unlock()
	for k := 0; k < 20; k++ {
		clk.advance(5 * time.Second)
		if err := s.Start(context.Background(), "a", zfile); err != nil {
			t.Errorf("Start: %v", err)
		}
	}
	s.mu.Lock()
	if f.n("a") != 1 || p.failures != 0 || len(p.bad) != 0 {
		t.Errorf("downloads %d failures %d bad %v", f.n("a"), p.failures, p.bad)
	}
	s.mu.Unlock()
}

func TestZEB5bRiderBlamesUnsure(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error {
		return fmt.Errorf("%w: %w", slskd.ErrUnreachable, context.DeadlineExceeded)
	}
	f.tr = func(u string) (slskd.Transfer, bool, error) { return slskd.Transfer{}, false, errors.New("slskd hung") }
	s.Start(context.Background(), "a", zfile) // the attempt is now unsure
	f.dl = nil
	go func() {
		for i := 0; i < 30; i++ {
			time.Sleep(10 * time.Millisecond)
			clk.advance(time.Second)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	st, _ := tplay(s, ctx, "a")
	p := zeplay(s, "a")
	s.mu.Lock()
	t.Logf("rider status %d failures=%d bad=%v cool=%q", st, p.failures, p.bad, p.coolReason)
	if p.failures != 0 || len(p.bad) != 0 {
		t.Errorf("the user was blamed for an attempt slskd never answered for, while slskd was unreadable: failures=%d reason=%q", p.failures, p.coolReason)
	}
	s.mu.Unlock()
}

// B6: slskd down: each of several listeners gets an error within the open limit, nobody blamed, no spin.
func TestZEB6SlskdDown(t *testing.T) {
	for _, down := range []error{slskd.ErrUnreachable, slskd.ErrNotConnected, slskd.ErrBusy} {
		s, f, _, _, _ := tsetup(t)
		s.OpenLimit = 800 * time.Millisecond
		s.BusyWait = 20 * time.Millisecond
		f.dl = func(ctx context.Context, user string, n int) error { return fmt.Errorf("x: %w", down) }
		var ru0, ru1 syscallRusage
		ru0 = rusage()
		var wg sync.WaitGroup
		var mu sync.Mutex
		var worst time.Duration
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				t0 := time.Now()
				st, _ := tplay(s, context.Background(), "a")
				d := time.Since(t0)
				mu.Lock()
				if d > worst {
					worst = d
				}
				mu.Unlock()
				if st == 200 {
					t.Errorf("status 200")
				}
			}()
		}
		wg.Wait()
		ru1 = rusage()
		p := zeplay(s, "a")
		s.mu.Lock()
		t.Logf("%v: worst %v, cpu %v, downloads %d, failures %d bad %v", down, worst, ru1.sub(ru0), f.n("a"), p.failures, p.bad)
		if worst > s.OpenLimit+200*time.Millisecond || p.failures != 0 || len(p.bad) != 0 {
			t.Errorf("%v: worst %v failures %d", down, worst, p.failures)
		}
		s.mu.Unlock()
	}
}

// B6b: Start keeps returning nil but nothing starts: a play that moves to another source each time? count Start calls (spin).
func TestZEB6bNoSpin(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	s.OpenLimit = 600 * time.Millisecond
	// Download succeeds but a competing "request" immediately cancels the attempt, as a reader's next would
	f.dl = func(ctx context.Context, user string, n int) error {
		s.mu.Lock()
		p := s.plays["a\x00"+zremote]
		p.asking = false // another request moved the play on (stale answer)
		p.started = time.Time{}
		s.mu.Unlock()
		return nil
	}
	ru0 := rusage()
	t0 := time.Now()
	st, _ := tplay(s, context.Background(), "a")
	t.Logf("status %d after %v cpu %v downloads %d", st, time.Since(t0), rusage().sub(ru0), f.n("a"))
}

// B7: Queued remotely for hours, and a Queued record for a dropped transfer.
func TestZEB7QueuedForHours(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	var trs int
	var mu sync.Mutex
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		mu.Lock()
		trs++
		mu.Unlock()
		return slskd.Transfer{State: "Queued, Remotely"}, true, nil
	}
	g0 := runtime.NumGoroutine()
	s.Start(context.Background(), "a", zfile)
	for i := 0; i < 5*3600/5; i++ {
		clk.advance(5 * time.Second)
		if err := s.Start(context.Background(), "a", zfile); err != nil {
			t.Fatal(err)
		}
	}
	p := zeplay(s, "a")
	s.mu.Lock()
	t.Logf("5 h: downloads %d transfer looks %d failures %d goroutines %d->%d plays %d", f.n("a"), trs, p.failures, g0, runtime.NumGoroutine(), len(s.plays))
	if f.n("a") != 1 || p.failures != 0 {
		t.Errorf("downloads %d failures %d", f.n("a"), p.failures)
	}
	s.mu.Unlock()
}

// B8: rule 9 with looked.
func TestZEB8Revive(t *testing.T) {
	mk := func() (*Server, *tfake, *zclock, *[]int64, *sync.Mutex) {
		s, f, clk, _, _ := tsetup(t)
		s.ReviveEvery = time.Millisecond
		var mu sync.Mutex
		vals := []int64{}
		cur := int64(0)
		f.tr = func(u string) (slskd.Transfer, bool, error) {
			mu.Lock()
			defer mu.Unlock()
			return slskd.Transfer{State: "InProgress", BytesTransferred: cur}, true, nil
		}
		_ = vals
		return s, f, clk, &vals, &mu
	}
	_ = mk
	set := func(f *tfake, n int64) {
		f.mu.Lock()
		f.tr = func(u string) (slskd.Transfer, bool, error) {
			return slskd.Transfer{State: "InProgress", BytesTransferred: n}, true, nil
		}
		f.mu.Unlock()
	}
	cool := func(s *Server) {
		s.mu.Lock()
		p := s.state("a", zfile)
		s.exhaust(p, "test")
		s.mu.Unlock()
	}
	// frozen
	s, f, _, _, _ := tsetup(t)
	s.ReviveEvery = time.Millisecond
	set(f, 1000)
	cool(s)
	for i := 0; i < 5; i++ {
		time.Sleep(3 * time.Millisecond)
		if _, ok := s.Cooling("a", zfile); !ok {
			t.Fatalf("frozen record revived the file at look %d", i)
		}
	}
	// moving
	for _, n := range []int64{1500, 2000} {
		set(f, n)
		time.Sleep(3 * time.Millisecond)
		_, ok := s.Cooling("a", zfile)
		t.Logf("moving look at %d: cooling=%v", n, ok)
	}
	if _, ok := s.Cooling("a", zfile); ok {
		t.Errorf("a moving record did not revive")
	}
	if f.n("a") != 0 {
		t.Errorf("Download during revive")
	}
	// froze just before the cool-down: seen=5000 via a reader; cool-down; looks at 5000 twice, never revive; then looked cleared at second cool-down
	s, f, _, _, _ = tsetup(t)
	s.ReviveEvery = time.Millisecond
	set(f, 3000)
	s.note("a", zfile, "a", 3000)
	cool(s)
	for i := 0; i < 4; i++ {
		time.Sleep(3 * time.Millisecond)
		if _, ok := s.Cooling("a", zfile); !ok {
			t.Fatalf("record frozen before the cool-down revived at look %d", i)
		}
	}
	set(f, 3500)
	time.Sleep(3 * time.Millisecond)
	if _, ok := s.Cooling("a", zfile); ok {
		t.Errorf("rise during the cool-down not noticed")
	}
	// second cool-down: looked must be cleared: one look at a much higher count must not revive
	cool(s)
	set(f, 9000)
	time.Sleep(3 * time.Millisecond)
	if _, ok := s.Cooling("a", zfile); !ok {
		t.Errorf("first look of a new cool-down revived (looked not cleared)")
	}
}

// A reader's Start never downloads while a reader judges: concurrent Starts, Cooling, succeeded under -race.
func TestZEB9ConcurrentMix(t *testing.T) {
	for run := 0; run < 60; run++ {
		s, f, clk, down, inc := tsetup(t, "b")
		s.ReviveEvery = time.Millisecond
		s.FirstByte = 200 * time.Millisecond
		var cnt int
		var cm sync.Mutex
		var dwg sync.WaitGroup
		f.dl = func(ctx context.Context, user string, n int) error {
			cm.Lock()
			cnt++
			c := cnt
			cm.Unlock()
			if c == 1 {
				<-ctx.Done()
				return ctx.Err()
			}
			if user == "b" {
				dwg.Add(1)
				go func() { defer dwg.Done(); tdeliver(inc, down, "b", zfile.Size, 5*time.Millisecond) }()
			}
			return nil
		}
		f.tr = func(u string) (slskd.Transfer, bool, error) { return slskd.Transfer{}, false, nil }
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		s.Start(ctx, "a", zfile)
		cancel()
		clk.advance(5500 * time.Millisecond)
		var wg sync.WaitGroup
		for k := 0; k < 4; k++ {
			wg.Add(1)
			go func(k int) {
				defer wg.Done()
				ctx, c := context.WithTimeout(context.Background(), 2*time.Second)
				defer c()
				switch k % 3 {
				case 0:
					tplay(s, ctx, "a")
				case 1:
					s.Start(ctx, "a", zfile)
				case 2:
					s.Cooling("a", zfile)
				}
			}(k)
		}
		wg.Wait()
		dwg.Wait()
		if f.n("a") > 1 || f.n("b") > 1 {
			t.Errorf("run %d: a=%d b=%d", run, f.n("a"), f.n("b"))
		}
	}
}

var _ = os.Stat
var _ = filepath.Join

// B1c: same, but the rescue finds a deliverer: the new user is not asked, the file cools.
func TestZEB1cRescueFindsButCooled(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	s.RescueWait = 3 * time.Second
	release := make(chan struct{})
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		<-release
		return []Source{{User: "z", File: file}}, nil
	}
	s.Start(context.Background(), "a", zfile)
	a := Source{User: "a", File: zfile}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s.next(context.Background(), "a", zfile, a, "nothing arrived in 9s") }()
	time.Sleep(30 * time.Millisecond)
	wctx, wcancel := context.WithCancel(context.Background())
	go func() { defer wg.Done(); s.next(wctx, "a", zfile, a, "nothing arrived in 9s") }()
	time.Sleep(30 * time.Millisecond)
	wcancel()
	time.Sleep(30 * time.Millisecond)
	s.Start(context.Background(), "a", zfile)
	close(release)
	wg.Wait()
	err := s.Start(context.Background(), "a", zfile)
	t.Logf("after the rescue found z: Start -> %v; downloads a=%d z=%d", err, f.n("a"), f.n("z"))
	if f.n("z") != 0 {
		t.Logf("z asked")
	}
	clk.advance(30 * time.Second)
	err = s.Start(context.Background(), "a", zfile)
	t.Logf("30 s later: %v z=%d", err, f.n("z"))
	if err != nil {
		t.Errorf("rescue found z but the file stays cooling: %v", err)
	}
}

// B5c: an unsure attempt (slskd never answered) is judged by a rider at once from an OLD terminal record.
func TestZEB5cRiderOldRejectedRecord(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error {
		return fmt.Errorf("%w: %w", slskd.ErrUnreachable, context.DeadlineExceeded)
	}
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Completed, Rejected", RequestedAt: "2020-01-01T00:00:00"}, true, nil // from long ago
	}
	s.Start(context.Background(), "a", zfile) // cut: unsure, nothing learned
	f.dl = nil
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	st, _ := tplay(s, ctx, "a") // Ether's retry two seconds later
	p := zeplay(s, "a")
	s.mu.Lock()
	t.Logf("rider status %d failures=%d cool for %v reason=%q downloads=%d", st, p.failures, p.coolUntil.Sub(clk.now()), p.coolReason, f.n("a"))
	if p.failures != 0 {
		t.Errorf("an attempt slskd never answered for was judged from an old record: failures=%d cool %v", p.failures, p.coolUntil.Sub(clk.now()))
	}
	s.mu.Unlock()
}

// after a first-byte failure and the cool-down, a user for whom slskd still holds a queued transfer is asked again.
func TestZEB7bQueuedThenReask(t *testing.T) {
	s, f, clk, _, _ := tsetup(t)
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Queued, Remotely"}, true, nil
	}
	go func() {
		for i := 0; i < 30; i++ {
			time.Sleep(10 * time.Millisecond)
			clk.advance(time.Second)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	tplay(s, ctx, "a")
	cancel()
	clk.advance(61 * time.Second)
	s.Start(context.Background(), "a", zfile)
	t.Logf("downloads to a: %d (slskd still holds the queued transfer)", f.n("a"))
}
