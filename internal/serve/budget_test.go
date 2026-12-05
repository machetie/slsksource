package serve

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
)

// budgetPlay is one press of the song with a budget on the request, as the
// fallback layer makes it.
func budgetPlay(s *Server, budget time.Duration) (int, time.Duration) {
	r := httptest.NewRequest(http.MethodGet, "/play/id/0", nil)
	r = r.WithContext(WithBudget(r.Context(), budget))
	w := httptest.NewRecorder()
	start := time.Now()
	s.Play(w, r, "peer", track)
	return w.Code, time.Since(start)
}

// Three peers that take the request and send nothing: the press ends by its
// budget (plus a little), not after the three first-byte waits.
func TestPressNeverExceedsBudget(t *testing.T) {
	s, d, _, _ := setup(t)
	d.silent = map[string]bool{"peer": true, "alt1": true, "alt2": true}
	s.Alternates = func(user string, f library.File) []Source {
		return []Source{{User: "alt1", File: f}, {User: "alt2", File: f}}
	}
	s.FirstByte, s.Stall = 600*time.Millisecond, 20*time.Second
	const budget = 1500 * time.Millisecond
	code, took := budgetPlay(s, budget)
	if code != http.StatusBadGateway {
		t.Errorf("status %d, want 502", code)
	}
	if took > budget+time.Second {
		t.Errorf("the press took %s, budget %s", took, budget)
	}
	d.mu.Lock()
	n := d.downloads
	d.mu.Unlock()
	if n != 2 {
		t.Errorf("downloads %d: the third copy would not have fitted and must not be asked", n)
	}
}

func TestSkipsRescueWhenNoTimeLeft(t *testing.T) {
	run := func(budget time.Duration) int32 {
		s, d, _, _ := setup(t)
		d.silent = map[string]bool{"peer": true}
		var calls atomic.Int32
		s.Rescue = func(ctx context.Context, f library.File) ([]Source, error) {
			calls.Add(1)
			return nil, nil
		}
		s.FirstByte, s.RescueWait, s.Stall = 600*time.Millisecond, 300*time.Millisecond, 20*time.Second
		if code, _ := budgetPlay(s, budget); code != http.StatusBadGateway {
			t.Errorf("status %d", code)
		}
		return calls.Load()
	}
	if n := run(800 * time.Millisecond); n != 0 {
		t.Errorf("rescue search ran %d times with no time left for the copy it might find", n)
	}
	if n := run(10 * time.Second); n != 1 {
		t.Errorf("with time to spare the rescue search runs once, got %d", n)
	}
}

func TestFirstByteShrinksToFit(t *testing.T) {
	s, _, _, _ := setup(t)
	s.FirstByte = 800 * time.Millisecond // floor 355ms, margin 177ms
	now := s.clock()
	if got := s.firstByteIn(context.Background(), now); got != 800*time.Millisecond {
		t.Errorf("without a budget: %s", got)
	}
	if got := s.firstByteIn(WithBudget(context.Background(), 10*time.Second), now); got != 800*time.Millisecond {
		t.Errorf("plenty of time left: %s", got)
	}
	got := s.firstByteIn(WithBudget(context.Background(), 700*time.Millisecond), now)
	if got >= 700*time.Millisecond || got < 480*time.Millisecond {
		t.Errorf("shrunk to fit the budget less the margin (about 520ms): %s", got)
	}
	if got := s.firstByteIn(WithBudget(context.Background(), 100*time.Millisecond), now); got != s.hopFloor() {
		t.Errorf("never below the floor %s: %s", s.hopFloor(), got)
	}
	if _, ok := s.SearchTime(WithBudget(context.Background(), 100*time.Millisecond), time.Second); ok {
		t.Error("no search with no time for the copy it would find")
	}
}

func TestBudgetIsSetOnceAndPressBudgetDefaults(t *testing.T) {
	s := &Server{}
	if s.PressBudget() != 20*time.Second {
		t.Errorf("default %s", s.PressBudget())
	}
	ctx := WithBudget(context.Background(), time.Hour)
	if again := WithBudget(ctx, time.Second); again != ctx {
		t.Error("a press that has a budget keeps it")
	}
}
