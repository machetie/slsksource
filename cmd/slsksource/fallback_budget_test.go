package main

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/serve"
)

// budgetPlayer is the fake player with the budget methods serve.Server has:
// a copy needs 200 ms, a search may use what is left beyond that.
type budgetPlayer struct {
	*fakePlayer
	total time.Duration
}

func (b budgetPlayer) PressBudget() time.Duration { return b.total }

func (b budgetPlayer) SearchTime(ctx context.Context, want time.Duration) (time.Duration, bool) {
	left, ok := serve.BudgetLeft(ctx)
	if !ok {
		return want, true
	}
	if left-200*time.Millisecond < 50*time.Millisecond {
		return 0, false
	}
	return min(want, left-200*time.Millisecond), true
}

func playBudget(total time.Duration) (finds int, code int, took time.Duration) {
	p := &fakePlayer{works: map[string]bool{"bob": true}, delay: 300 * time.Millisecond}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := &fallback{player: budgetPlayer{p, total}, find: fd.find}
	r := httptest.NewRequest("GET", "/play/id/0", nil)
	w := httptest.NewRecorder()
	start := time.Now()
	fb.Play(w, r, "alice", testRelease, orig)
	return fd.n(), w.Code, time.Since(start)
}

// The first copy takes 300 ms to fail; with 400 ms in all there is no time
// left to look for or try another, so the press ends there.
func TestFallbackBudgetSkipsTheFindWhenNoTimeLeft(t *testing.T) {
	finds, code, took := playBudget(400 * time.Millisecond)
	if finds != 0 || code != 502 {
		t.Errorf("finds=%d code=%d", finds, code)
	}
	if took > time.Second {
		t.Errorf("took %s", took)
	}
	// With time to spare, the other copy is looked for and played.
	finds, code, _ = playBudget(5 * time.Second)
	if finds != 1 || code != 200 {
		t.Errorf("with time: finds=%d code=%d", finds, code)
	}
}
