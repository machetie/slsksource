package serve

import (
	"context"
	"fmt"
	"io"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// zkenv builds a small server over a tfake with a record that follows the partial file.
func zkenv(root string) (*Server, *tfake, *zclock, string, string) {
	down, inc := filepath.Join(root, "down"), filepath.Join(root, "inc")
	os.MkdirAll(down, 0o755)
	os.MkdirAll(inc, 0o755)
	f := &tfake{downs: map[string]int{}}
	clk := &zclock{}
	s := &Server{Daemon: func() Daemon { return f }, DownloadsDir: func() string { return down }, IncompleteDir: func() string { return inc },
		Stall: 700 * time.Millisecond, Poll: 5 * time.Millisecond, OpenLimit: 800 * time.Millisecond, now: clk.now, BusyWait: 5 * time.Millisecond, RescueWait: 1500 * time.Millisecond}
	f.tr = func(user string) (slskd.Transfer, bool, error) {
		pp := filepath.Join(inc, user, "Album", "01 Song.flac")
		if st, err := os.Stat(pp); err == nil {
			return slskd.Transfer{Filename: zremote, State: "InProgress", BytesTransferred: st.Size()}, true, nil
		}
		return slskd.Transfer{}, false, nil
	}
	return s, f, clk, down, inc
}

// zkwrite writes the file for user in `chunks` pieces, gap apart, starting after `after`; stopAt chunks (< chunks) = dies.
var zkDebug bool

func zkwrite(inc, down, user string, after time.Duration, chunks, stopAt int, gap func() time.Duration, finish bool) {
	time.Sleep(after)
	data := zdata(zfile.Size)
	step := int(zfile.Size) / chunks
	for i := 0; i < stopAt; i++ {
		lo, hi := i*step, (i+1)*step
		if i == chunks-1 {
			hi = int(zfile.Size)
		}
		ziAppend(inc, user, data[lo:hi])
		if zkDebug {
			fmt.Println("chunk", user, i, time.Now().Format("05.000"))
		}
		time.Sleep(gap())
	}
	if finish && stopAt == chunks {
		os.MkdirAll(filepath.Join(down, "Album"), 0o755)
		os.Rename(filepath.Join(inc, user, "Album", "01 Song.flac"), filepath.Join(down, "Album", "01 Song.flac"))
	}
}

// zkLate: one to three requests; user a is silent when judged (clock +10 s), the rescue search runs for a random time,
// and a starts to write during it (or not): fully, half then dead, or a trickle. The rescue may find a deliverer z.
func zkLate(seed int64) (viol []string, trace string) {
	rng := rand.New(rand.NewSource(seed))
	root, _ := os.MkdirTemp("", "zk")
	defer os.RemoveAll(root)
	s, f, clk, down, inc := zkenv(root)
	s.OpenLimit = 3 * time.Second
	nreq := 1 + rng.Intn(3)
	rescueFor := time.Duration(100+rng.Intn(800)) * time.Millisecond
	startAt := time.Duration(rng.Intn(1100)) * time.Millisecond
	kind := rng.Intn(4) // 0 full, 1 half & dead, 2 a few bytes & dead, 3 never
	zfinds := rng.Intn(3)
	var searches int32
	var smu sync.Mutex
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		smu.Lock()
		searches++
		smu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(rescueFor):
		}
		if zfinds > 0 {
			return []Source{{User: "z", File: file}}, nil
		}
		return nil, nil
	}
	zreliable := zfinds == 1
	var asked sync.Map
	f.dl = func(ctx context.Context, user string, n int) error {
		if user == "z" && zreliable {
			go zkwrite(inc, down, "z", 20*time.Millisecond, 10, 10, func() time.Duration { return 20 * time.Millisecond }, true)
		}
		asked.Store(user, true)
		return nil
	}
	if err := s.Start(context.Background(), "a", zfile); err != nil {
		return []string{"start: " + err.Error()}, ""
	}
	clk.advance(10 * time.Second)
	stop := make(chan struct{})
	ziFakeSeconds(clk, stop, 200*time.Millisecond, time.Second)
	gap := func() time.Duration { return time.Duration(10+rng.Intn(50)) * time.Millisecond }
	g1, g2, g3 := gap(), gap(), gap()
	_ = g2
	_ = g3
	switch kind {
	case 0:
		go zkwrite(inc, down, "a", startAt, 10, 10, func() time.Duration { return g1 }, true)
	case 1:
		go zkwrite(inc, down, "a", startAt, 10, 5, func() time.Duration { return g1 }, false)
	case 2:
		go zkwrite(inc, down, "a", startAt, 100, 1, func() time.Duration { return g1 }, false)
	}
	var mu sync.Mutex
	var res []string
	var wg sync.WaitGroup
	full := 0
	for i := 0; i < nreq; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, c := context.WithTimeout(context.Background(), 4*time.Second)
			defer c()
			st, n := zhplay(s, ctx, "a", "")
			mu.Lock()
			res = append(res, fmt.Sprintf("req%d %d/%d", i, st, n))
			if st == 200 && n == int(zfile.Size) {
				full++
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	// Ether asks again: up to three more requests, until one plays the file
	for k := 0; k < 5 && full == 0; k++ {
		time.Sleep(1200 * time.Millisecond)
		ctx, c := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		st, n := zhplay(s, ctx, "a", "")
		c()
		res = append(res, fmt.Sprintf("retry%d %d/%d", k, st, n))
		if st == 200 && n == int(zfile.Size) {
			full++
		}
	}
	close(stop)
	fail, bad, cool, _, _ := zfstate(s, "a")
	na, nz := f.n("a"), f.n("z")
	trace = fmt.Sprintf("seed %d nreq %d kind %d rescueFor %v startAt %v zfinds %d: %v failures=%d bad=%v cool=%v a=%d z=%d searches=%d", seed, nreq, kind, rescueFor, startAt, zfinds, res, fail, bad, cool, na, nz, searches)
	if na > 1 || nz > 1 {
		viol = append(viol, "asked twice")
	}
	if fail > 1 {
		viol = append(viol, "failures above 1")
	}
	// a delivers fully, and starts before the judgement could be final: somebody must be played in full
	if kind == 0 && full == 0 {
		viol = append(viol, "a delivers fully but nobody got the file")
	}
	if zfinds == 1 && full == 0 {
		viol = append(viol, "a reliable deliverer was found by the search but nobody got the file")
	}
	if (kind == 1 || kind == 2 || kind == 3) && zfinds != 1 && full == 0 && fail != 1 {
		viol = append(viol, fmt.Sprintf("a died and nothing else delivers: want failures 1 and cooling, got %d cool=%v", fail, cool))
	}
	if searches > 1 {
		viol = append(viol, "more than one rescue search")
	}
	return
}

func TestZKLateSeeds(t *testing.T) {
	if lp := os.Getenv("ZKLOG"); lp != "" {
		lf, _ := os.Create(lp)
		log.SetOutput(lf)
		defer log.SetOutput(io.Discard)
	}
	n := modelSeeds()
	if v := os.Getenv("ZKN"); v != "" {
		fmt.Sscan(v, &n)
	}
	base := runtime.NumGoroutine()
	var mu sync.Mutex
	bad := 0
	sem := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for s := int64(70000); s < 70000+n; s++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(s int64) {
			defer wg.Done()
			defer func() { <-sem }()
			v, tr := zkLate(s)
			if len(v) > 0 {
				mu.Lock()
				bad++
				t.Logf("VIOLATION %v\n   %s", v, tr)
				mu.Unlock()
			}
		}(s)
	}
	wg.Wait()
	time.Sleep(2 * time.Second)
	if after := runtime.NumGoroutine(); after > base+2 {
		buf := make([]byte, 1<<20)
		m := runtime.Stack(buf, true)
		t.Errorf("goroutines %d -> %d\n%s", base, after, buf[:m])
	}
	if bad > 0 {
		t.Errorf("%d of %d seeds violated", bad, n)
	}
}

// zkSeek: a slow deliverer (a) plays request A from 0; seeking requests come at random times.
// A must be played in full, byte-exact; nobody may be blamed; nobody else asked.
func zkSeek(seed int64) (viol []string, trace string) {
	rng := rand.New(rand.NewSource(seed))
	root, _ := os.MkdirTemp("", "zk")
	defer os.RemoveAll(root)
	s, f, clk, down, inc := zkenv(root)
	s.Alternates = func(user string, file library.File) []Source { return []Source{{User: "b", File: file}} }
	s.OpenLimit = time.Duration(400+rng.Intn(500)) * time.Millisecond
	s.Stall = s.OpenLimit + time.Duration(200+rng.Intn(400))*time.Millisecond // as in production: stall (90 s) above the open limit (25 s)
	chunks := 8 + rng.Intn(8)
	maxGap := 40 + rng.Intn(int(s.OpenLimit/time.Millisecond)/2)
	startDelay := time.Duration(rng.Intn(150)) * time.Millisecond
	f.dl = func(ctx context.Context, user string, n int) error {
		if user == "a" {
			go zkwrite(inc, down, "a", startDelay, chunks, chunks, func() time.Duration { return time.Duration(20+rand.Intn(maxGap)) * time.Millisecond }, true)
		}
		return nil
	}
	stop := make(chan struct{})
	ziFakeSeconds(clk, stop, 100*time.Millisecond, time.Second)
	nseek := 1 + rng.Intn(3)
	var mu sync.Mutex
	var res []string
	var wg sync.WaitGroup
	okA := false
	wg.Add(1 + nseek)
	go func() {
		defer wg.Done()
		ctx, c := context.WithTimeout(context.Background(), 8*time.Second)
		defer c()
		st, n := zhplay(s, ctx, "a", "")
		mu.Lock()
		res = append(res, fmt.Sprintf("A %d/%d", st, n))
		okA = st == 200 && n == int(zfile.Size)
		mu.Unlock()
	}()
	for i := 0; i < nseek; i++ {
		at := time.Duration(rng.Intn(1500)) * time.Millisecond
		from := 20000 + rng.Intn(79000)
		go func(i int) {
			defer wg.Done()
			time.Sleep(at)
			ctx, c := context.WithTimeout(context.Background(), 6*time.Second)
			defer c()
			st, n := zhplay(s, ctx, "a", fmt.Sprintf("bytes=%d-", from))
			mu.Lock()
			res = append(res, fmt.Sprintf("S%d@%v from %d: %d/%d", i, at, from, st, n))
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	close(stop)
	fail, bad, cool, _, _ := zfstate(s, "a")
	trace = fmt.Sprintf("seed %d chunks %d maxGap %d open %v stall %v: %v failures=%d bad=%v cool=%v a=%d b=%d", seed, chunks, maxGap, s.OpenLimit, s.Stall, res, fail, bad, cool, f.n("a"), f.n("b"))
	if !okA {
		viol = append(viol, "playback in progress was cut or not served")
	}
	if len(bad) > 0 || fail > 0 || f.n("b") > 0 || f.n("a") > 1 {
		viol = append(viol, "a delivering source was blamed or another asked")
	}
	return
}

func TestZKSeekSeeds(t *testing.T) {
	n := modelSeeds()
	if v := os.Getenv("ZKN"); v != "" {
		fmt.Sscan(v, &n)
	}
	var mu sync.Mutex
	bad := 0
	sem := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for s := int64(80000); s < 80000+n; s++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(s int64) {
			defer wg.Done()
			defer func() { <-sem }()
			v, tr := zkSeek(s)
			if len(v) > 0 {
				mu.Lock()
				bad++
				t.Logf("VIOLATION %v\n   %s", v, tr)
				mu.Unlock()
			}
		}(s)
	}
	wg.Wait()
	if bad > 0 {
		t.Errorf("%d of %d seeds violated", bad, n)
	}
}

var _ = strings.Join

func TestZKOneSeek(t *testing.T) {
	var seed int64
	if os.Getenv("ZSEED") == "" {
		t.Skip()
	}
	fmt.Sscan(os.Getenv("ZSEED"), &seed)
	log.SetOutput(os.Stdout)
	zkDebug = true
	defer log.SetOutput(io.Discard)
	v, tr := zkSeek(seed)
	t.Logf("%v\n%s", v, tr)
}
