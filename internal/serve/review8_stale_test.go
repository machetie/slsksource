package serve

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Two playing requests from 0 read a's first 20000 bytes (R2 300 ms after R1), then a dies. R1's stall rule judges a
// and the play moves to b. R2's own lastProgress is 300 ms younger: when it expires, R2 reads src = b and calls
// next(b, "stalled"): b, asked 300 ms ago, is marked bad and tried although it would deliver 600 ms after being asked.
func TestZLStalePlayerJudgesNextSource(t *testing.T) {
	s, f, clk, down, inc := tsetup(t, "b")
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 1500 * time.Millisecond
	s.RescueWait = 200 * time.Millisecond
	f.dl = func(ctx context.Context, user string, n int) error {
		if user == "b" {
			go func() {
				time.Sleep(600 * time.Millisecond) // within the first-byte wait (9 s fake)
				tdeliver(inc, down, "b", zfile.Size, 20*time.Millisecond)
			}()
		}
		return nil
	}
	ziAppend(inc, "a", zdata(20000))
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		t.Fatal(err)
	}
	clk.advance(1 * time.Second)
	stopc := make(chan struct{})
	defer close(stopc)
	ziFakeSeconds(clk, stopc, 100*time.Millisecond, 100*time.Millisecond) // real time pace: first byte 9 s = 9 s
	var wg sync.WaitGroup
	res := make([]string, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 300 * time.Millisecond)
			ctx, c := context.WithTimeout(context.Background(), 6*time.Second)
			defer c()
			st, n := zhplay(s, ctx, "a", "")
			res[i] = time.Now().Format("05.000")
			t.Logf("R%d: %d/%d ended %s", i+1, st, n, res[i])
		}(i)
	}
	wg.Wait()
	fail, bad, cool, _, tried := zfstate(s, "a")
	t.Logf("failures=%d bad=%v cool=%v tried=%d a=%d b=%d", fail, bad, cool, tried, f.n("a"), f.n("b"))
	if len(bad) > 1 || fail > 0 {
		t.Errorf("b (asked 300 ms earlier, delivering 600 ms after being asked) was judged: bad=%v failures=%d", bad, fail)
	}
}
