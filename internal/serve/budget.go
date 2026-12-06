package serve

import (
	"context"
	"time"
)

// One press (a request for a song, with the copies tried for it) has one total
// budget, so that Ether's own limit for opening a stream is not overrun by
// copy after copy. The budget is a deadline carried in the context (WithBudget);
// it only bounds the wait for the first byte: from the first byte sent (or
// for a read that does not start at byte 0) it does not apply at all. It runs on the wall clock, like the waits it bounds.

type budgetKey struct{}

// defaultBudget leaves Ether, which gives an open 30 s, 10 s to spare.
const defaultBudget = 20 * time.Second

// PressBudget is the total time one press may wait for its first byte.
func (s *Server) PressBudget() time.Duration {
	if s.Budget > 0 {
		return s.Budget
	}
	return defaultBudget
}

// WithBudget returns ctx with a budget of total starting now; a ctx that has
// one already is returned as it is, so that the first call of a press sets it.
func WithBudget(ctx context.Context, total time.Duration) context.Context {
	if _, ok := budgetEnd(ctx); ok {
		return ctx
	}
	return context.WithValue(ctx, budgetKey{}, time.Now().Add(total))
}

func budgetEnd(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(budgetKey{}).(time.Time)
	return t, ok && !t.IsZero()
}

// WithoutBudget returns ctx with no budget: once a press has sent bytes, or
// when a request reads from the middle of the file, the budget no longer applies.
func WithoutBudget(ctx context.Context) context.Context {
	if _, ok := budgetEnd(ctx); !ok {
		return ctx
	}
	return context.WithValue(ctx, budgetKey{}, time.Time{})
}

// BudgetLeft is the time left of the press's budget; ok is false without one.
func BudgetLeft(ctx context.Context) (time.Duration, bool) {
	end, ok := budgetEnd(ctx)
	if !ok {
		return 0, false
	}
	return time.Until(end), true
}

// hopFloor and hopMargin scale with FirstByte (9 s: 4 s and 2 s): a copy is
// given at least the floor to deliver, and the press keeps the margin spare.
func (s *Server) hopFloor() time.Duration  { return min(4*time.Second, s.firstByte()*4/9) }
func (s *Server) hopMargin() time.Duration { return min(2*time.Second, s.firstByte()*2/9) }

// HopNeeds is the least time left for which another copy is worth starting.
func (s *Server) HopNeeds() time.Duration { return s.hopFloor() + s.hopMargin() }

// SearchTime is how long a search for more copies may take: want, or less so
// that a copy it finds can still be given HopNeeds. ok is false when that
// leaves no useful time (then no search is made). Without a budget: want.
func (s *Server) SearchTime(ctx context.Context, want time.Duration) (time.Duration, bool) {
	left, ok := BudgetLeft(ctx)
	if !ok {
		return want, true
	}
	avail := left - s.HopNeeds()
	if avail < s.hopMargin() {
		return 0, false
	}
	return min(want, avail), true
}

// firstByteIn is how long the source asked at started may take to deliver its
// first byte: FirstByte, shrunk so that the press ends by its budget less the
// margin, but never below the floor.
func (s *Server) firstByteIn(ctx context.Context, started time.Time) time.Duration {
	fb := s.firstByte()
	left, ok := BudgetLeft(ctx)
	if !ok {
		return fb
	}
	elapsed := s.clock().Sub(started)
	return max(s.hopFloor(), min(fb, left-s.hopMargin()+elapsed))
}

// openLimitIn is OpenLimit, or what is left of the budget when that is less.
func (s *Server) openLimitIn(ctx context.Context) time.Duration {
	lim := s.openLimit()
	if left, ok := BudgetLeft(ctx); ok {
		lim = min(lim, max(left, time.Millisecond))
	}
	return lim
}
