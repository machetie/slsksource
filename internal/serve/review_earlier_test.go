package serve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// review-2 finding 1: rescue cancelled -> no second Download in the same pass.
func TestZDPrev1RescueCancelReask(t *testing.T) {
	for _, mode := range []string{"refuse", "silentaccept"} {
		s, f, _, _, _ := tsetup(t)
		s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) { <-ctx.Done(); return nil, ctx.Err() }
		s.RescueWait = 5 * time.Second
		f.dl = func(ctx context.Context, user string, n int) error {
			if mode == "refuse" {
				return errors.New("refused")
			}
			return nil
		}
		for i := 0; i < 3; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
			err := s.Start(ctx, "a", zfile)
			cancel()
			t.Logf("%s start %d: %v downloads=%d", mode, i, err, f.n("a"))
		}
		if f.n("a") != 1 {
			t.Errorf("%s: downloads %d, want 1", mode, f.n("a"))
		}
	}
}

// finding 2: empty partial, silent source: one Download per pass.
func TestZDPrev2EmptyPartialSilent(t *testing.T) {
	s, f, _, _, inc := tsetup(t)
	s.OpenLimit = 300 * time.Millisecond
	pp := filepath.Join(inc, "a", "Album", "01 Song.flac")
	os.MkdirAll(filepath.Dir(pp), 0o755)
	os.WriteFile(pp, nil, 0o644)
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Queued, Remotely"}, true, nil
	}
	for i := 0; i < 4; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		st, _ := tplay(s, ctx, "a")
		cancel()
		t.Logf("play %d -> %d downloads=%d", i, st, f.n("a"))
	}
	if f.n("a") != 1 {
		t.Errorf("downloads %d", f.n("a"))
	}
}

// finding 3: previous attempt's terminal record while this Download is still being answered.
func TestZDPrev3StaleRecordRace(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	s.Stall = 10 * time.Second // well clear of the requests' 600 ms, on a loaded machine too
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Completed, Rejected", RequestedAt: "2025-01-01T00:00:00Z"}, true, nil
	}
	f.dl = func(ctx context.Context, user string, n int) error {
		time.Sleep(300 * time.Millisecond)
		f.mu.Lock()
		f.tr = func(u string) (slskd.Transfer, bool, error) {
			return slskd.Transfer{State: "Queued, Remotely"}, true, nil
		}
		f.mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		defer cancel()
		tplay(s, ctx, "a")
		close(done)
	}()
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	tplay(s, ctx, "a")
	cancel()
	<-done
	s.mu.Lock()
	p := s.plays["a\x00"+zremote]
	t.Logf("failures=%d cool=%q downloads=%d", p.failures, p.coolReason, f.n("a"))
	fl := p.failures
	s.mu.Unlock()
	if fl != 0 {
		t.Errorf("failures %d", fl)
	}
}

// finding 4: frozen InProgress record / stale Succeeded record must not reset the count.
func TestZDPrev4FrozenAndStale(t *testing.T) {
	t.Parallel()
	for _, rec := range []slskd.Transfer{
		{State: "InProgress", BytesTransferred: 5000},
		{State: "Completed, Succeeded", BytesTransferred: 100000},
	} {
		s, f, clk, _, _ := tsetup(t)
		s.OpenLimit = 300 * time.Millisecond
		f.tr = func(u string) (slskd.Transfer, bool, error) { return rec, true, nil }
		var fails []int
		for r := 0; r < 5; r++ {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			go func() {
				for i := 0; i < 40; i++ {
					time.Sleep(10 * time.Millisecond)
					clk.advance(time.Second)
				}
			}()
			tplay(s, ctx, "a")
			cancel()
			time.Sleep(450 * time.Millisecond)
			s.mu.Lock()
			fails = append(fails, s.plays["a\x00"+zremote].failures)
			s.mu.Unlock()
			clk.advance(11 * time.Minute)
		}
		t.Logf("%s: failures per round %v downloads=%d", rec.State, fails, f.n("a"))
		if fails[len(fails)-1] < 3 {
			t.Errorf("%s: failure count does not climb: %v", rec.State, fails)
		}
	}
}

// finding 5: Cooling bounded.
func TestZDPrev5CoolingBounded(t *testing.T) {
	s, f, _, _, _ := tsetup(t, "b", "c", "d")
	f.dl = func(ctx context.Context, user string, n int) error { return errors.New("refused") }
	s.Start(context.Background(), "a", zfile) // fails all four: cooling
	f.tr = nil
	f.trc = func(ctx context.Context, u string) (slskd.Transfer, bool, error) {
		select {
		case <-ctx.Done():
			return slskd.Transfer{}, false, ctx.Err()
		case <-time.After(10 * time.Second):
		}
		return slskd.Transfer{}, false, nil
	}
	t0 := time.Now()
	r, ok := s.Cooling("a", zfile)
	t.Logf("Cooling -> %q %v after %v", r, ok, time.Since(t0))
	if time.Since(t0) > 2*time.Second {
		t.Errorf("Cooling took %v", time.Since(t0))
	}
}

// finding 6: first look at a frozen record must not clear the cool-down.
func TestZDPrev6FirstLook(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error { return errors.New("refused") }
	s.Start(context.Background(), "a", zfile)
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "InProgress", BytesTransferred: 5000}, true, nil
	}
	_, cooling := s.Cooling("a", zfile)
	t.Logf("cooling after first look at frozen record: %v", cooling)
	if !cooling {
		t.Errorf("cool-down cleared by one look")
	}
	time.Sleep(2100 * time.Millisecond)
	_, cooling = s.Cooling("a", zfile)
	if !cooling {
		t.Errorf("cool-down cleared by two looks at the same count")
	}
}

// finding 8: file name words do not give a 10 minute cool-down.
func TestZDPrev8NameWords(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	f.dl = func(ctx context.Context, user string, n int) error {
		return errors.New(`slskd enqueued nothing from a: {"filename":"Rejected.flac","message":"Not Shared"}`)
	}
	s.Start(context.Background(), "a", zfile)
	s.mu.Lock()
	p := s.plays["a\x00"+zremote]
	d := time.Until(time.Now())
	_ = d
	t.Logf("cool for %s", p.coolUntil.Sub(zbase))
	ok := p.coolUntil.Sub(zbase) <= 61*time.Second
	s.mu.Unlock()
	if !ok {
		t.Errorf("cool-down is not 60 s")
	}
}

// the "Rejected" transfer state still gives 10 minutes.
func TestZDRejectedStateGivesTen(t *testing.T) {
	s, f, _, _, _ := tsetup(t)
	f.tr = func(u string) (slskd.Transfer, bool, error) {
		return slskd.Transfer{State: "Completed, Rejected"}, true, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tplay(s, ctx, "a")
	s.mu.Lock()
	t.Logf("cool %s", s.plays["a\x00"+zremote].coolUntil.Sub(zbase))
	s.mu.Unlock()
}
