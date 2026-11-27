package serve

import (
	"context"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/slskd"
)

// The first chunk lands while slskd's Transfer answer is slow, and the first-byte
// wait ends meanwhile: p was read empty before the call.
func TestZMFirstByteDuringSlowTransfer(t *testing.T) {
	s, f, clk, _, inc := tsetup(t)
	s.OpenLimit = 5 * time.Second
	s.Stall = 5 * time.Second
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(8500 * time.Millisecond)
	first := true
	f.trc = func(ctx context.Context, user string) (slskd.Transfer, bool, error) {
		if first {
			first = false
			ziAppend(inc, "a", zdata(10000)) // arrives at 8.5 s
			clk.advance(time.Second)         // slskd took 1 s to answer
		}
		return slskd.Transfer{Filename: zremote, State: "InProgress", BytesTransferred: 10000}, true, nil
	}
	ctx, c := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer c()
	zhplay(s, ctx, "a", "")
	fail, bad, _, _, _ := zfstate(s, "a")
	t.Logf("failures=%d bad=%v", fail, bad)
	if len(bad) > 0 {
		t.Errorf("a delivered at 8.5 s, judged for 'nothing arrived in 9s'")
	}
}
