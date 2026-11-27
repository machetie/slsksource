package serve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// Review 8 model: sources that deliver, pause (< Stall), die after some bytes, stay silent, refuse or start late;
// Ether-like clients (playing from 0, seeking ahead, abandoning at random, retrying every ~170 ms) mixed.
// Production proportions: first byte (9 s fake = 0.3 s real, clock runs 30x) < open limit 0.9 s < Stall 3 s.
type zlUser struct {
	name  string
	kind  string // good pauser dier silent refuse late
	delay time.Duration
	k     int           // chunks written before dying / pausing
	pause time.Duration // pauser
	gap   time.Duration
	last  atomic.Int64 // unix nano of last write
	wrote atomic.Int64
	once  sync.Once
	took  atomic.Bool
}

func zlPlay(s *Server, ctx context.Context, rng string) (int, []byte) {
	r := httptest.NewRequest(http.MethodGet, "/play", nil).WithContext(ctx)
	if rng != "" {
		r.Header.Set("Range", rng)
	}
	w := httptest.NewRecorder()
	s.Play(w, r, "a", zfile)
	return w.Code, w.Body.Bytes()
}

func zlRun(seed int64, live bool) (viol []string, trace string) {
	rng := rand.New(rand.NewSource(seed))
	root, _ := os.MkdirTemp("", "zl")
	defer os.RemoveAll(root)
	s, f, clk, down, inc := zkenv(root)
	s.Stall, s.OpenLimit, s.RescueWait = 3*time.Second, 900*time.Millisecond, time.Second
	nsrc := 1 + rng.Intn(3)
	names := []string{"a", "b", "c"}[:nsrc]
	users := map[string]*zlUser{}
	kinds := []string{"good", "pauser", "pauser", "dier", "dier", "silent", "refuse", "late"}
	hasReliable := false
	for _, n := range names {
		u := &zlUser{name: n, kind: kinds[rng.Intn(len(kinds))]}
		users[n] = u
	}
	if live {
		// at least one reliable user, at a random place
		ok := false
		for _, u := range users {
			if u.kind == "good" || u.kind == "pauser" || u.kind == "late" {
				ok = true
			}
		}
		if !ok {
			users[names[rng.Intn(nsrc)]].kind = []string{"good", "pauser", "late"}[rng.Intn(3)]
		}
	}
	for _, u := range users {
		u.delay = time.Duration(rng.Intn(500)) * time.Millisecond
		u.k = 1 + rng.Intn(6)
		u.pause = time.Duration(float64(s.Stall) * (0.25 + 0.6*rng.Float64()))
		u.gap = time.Duration(10+rng.Intn(80)) * time.Millisecond
		if u.kind == "late" {
			u.delay = 300*time.Millisecond + time.Duration(rng.Intn(1500))*time.Millisecond
			u.kind = "good"
			u.k = 10
		}
		if u.kind == "good" || u.kind == "pauser" {
			hasReliable = true
		}
	}
	s.Alternates = func(user string, file library.File) []Source {
		var out []Source
		for _, n := range names[1:] {
			out = append(out, Source{User: n, File: file})
		}
		return out
	}
	finds := rng.Intn(3) == 0 && live // the rescue search finds a good z sometimes
	z := &zlUser{name: "z", kind: "good", delay: 50 * time.Millisecond, k: 10, gap: 20 * time.Millisecond}
	users["z"] = z
	var searches atomic.Int32
	s.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
		searches.Add(1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		if finds {
			return []Source{{User: "z", File: file}}, nil
		}
		return nil, nil
	}
	prevTr := f.tr
	f.tr = func(user string) (slskd.Transfer, bool, error) {
		if tr, ok, err := prevTr(user); ok || err != nil {
			return tr, ok, err
		}
		if u := users[user]; u != nil && u.took.Load() {
			if _, err := os.Stat(filepath.Join(down, "Album", "01 Song.flac")); err != nil {
				return slskd.Transfer{Filename: zremote, State: "Queued, Remotely"}, true, nil
			}
		}
		return slskd.Transfer{}, false, nil
	}
	data := zdata(zfile.Size)
	var wwg sync.WaitGroup
	write := func(u *zlUser) {
		defer wwg.Done()
		time.Sleep(u.delay)
		step := int(zfile.Size) / 10
		wr := func(i int) {
			ziAppend(inc, u.name, data[i*step:(i+1)*step])
			u.last.Store(time.Now().UnixNano())
			u.wrote.Add(1)
		}
		switch u.kind {
		case "good":
			for i := 0; i < 10; i++ {
				wr(i)
				time.Sleep(u.gap)
			}
		case "pauser":
			k := min(u.k, 8)
			for i := 0; i < 10; i++ {
				wr(i)
				if i+1 == k || (u.k > 4 && i+1 == k/2) { // one or two pauses, each shorter than Stall
					time.Sleep(u.pause)
				} else {
					time.Sleep(u.gap)
				}
			}
		case "dier":
			for i := 0; i < u.k && i < 9; i++ {
				wr(i)
				time.Sleep(u.gap)
			}
			return
		default:
			return
		}
		os.MkdirAll(filepath.Join(down, "Album"), 0o755)
		os.Rename(filepath.Join(inc, u.name, "Album", "01 Song.flac"), filepath.Join(down, "Album", "01 Song.flac"))
	}
	var vmu sync.Mutex
	addv := func(format string, a ...any) {
		vmu.Lock()
		viol = append(viol, fmt.Sprintf(format, a...))
		vmu.Unlock()
	}
	key := "a\x00" + zremote
	dls := map[string]int{}
	f.dl = func(ctx context.Context, user string, n int) error {
		u := users[user]
		s.mu.Lock()
		if p := s.plays[key]; p != nil {
			if p.coolUntil.After(s.clock()) {
				addv("Download to %s during a cool-down", user)
			}
			if p.tried[user] {
				addv("Download to %s although it is tried in this pass", user)
			}
		}
		dls[user]++
		s.mu.Unlock()
		if u == nil {
			return errors.New("unknown")
		}
		if u.kind == "refuse" {
			return errors.New("refused")
		}
		took := true
		var cut error
		if rng2 := rand.Intn(10); rng2 < 3 { // slskd answers slowly: the listener may leave first
			select {
			case <-ctx.Done():
				cut = ctx.Err()
				took = rand.Intn(2) == 0
			case <-time.After(time.Duration(rand.Intn(250)) * time.Millisecond):
			}
		}
		if took {
			u.took.Store(true)
			u.once.Do(func() {
				wwg.Add(1)
				go write(u)
			})
		}
		return cut
	}
	stop := make(chan struct{})
	ziFakeSeconds(clk, stop, 100*time.Millisecond, 3*time.Second)
	t0 := time.Now()
	budget := time.Duration(nsrc)*(s.Stall+2*s.OpenLimit+800*time.Millisecond) + 2*time.Second
	if !live {
		budget = 9 * time.Second
	}
	// monitor
	var mon sync.WaitGroup
	done := make(chan struct{})
	badAt := map[string]time.Time{}
	var passEnds int
	var cuts []string
	mon.Add(1)
	go func() {
		defer mon.Done()
		prevF, prevTried := 0, 0
		prevBad := map[string]time.Time{}
		for {
			select {
			case <-done:
				return
			case <-time.After(2 * time.Millisecond):
			}
			s.mu.Lock()
			p := s.plays[key]
			if p == nil {
				s.mu.Unlock()
				continue
			}
			if p.failures > prevF+1 {
				addv("failure count jumped %d -> %d", prevF, p.failures)
			}
			if p.failures != prevF {
				passEnds++
			}
			if p.failures == prevF && prevTried > 0 && len(p.tried) == 0 && p.failures == 0 {
				passEnds++ // a success cleared the pass
			}
			prevTried = len(p.tried)
			prevF = p.failures
			now := time.Now()
			for u, at := range p.bad {
				if prev, ok := prevBad[u]; !ok || !prev.Equal(at) {
					prevBad[u] = at
					if _, seen := badAt[u]; !seen {
						badAt[u] = now
					}
					if uu := users[u]; uu != nil && uu.wrote.Load() > 0 {
						since := now.Sub(time.Unix(0, uu.last.Load()))
						// A first byte landing at the instant the first-byte wait
						// ends is judged by that wait, rightly: not a stall.
						firstByte := uu.wrote.Load() <= 1 && strings.HasPrefix(p.why, "nothing arrived")
						if since < s.Stall*8/10 && !firstByte {
							addv("%s (%s) marked bad %v after its last byte (< 0.8 Stall), why %q, wrote %d", u, uu.kind, since.Round(10*time.Millisecond), p.why, uu.wrote.Load())
						}
					}
				}
			}
			for u := range prevBad {
				if _, ok := p.bad[u]; !ok {
					delete(prevBad, u)
				}
			}
			s.mu.Unlock()
		}
	}()
	// clients
	var cwg sync.WaitGroup
	var success atomic.Bool
	var fromZero atomic.Int32
	var successReq atomic.Int32
	var tmu sync.Mutex
	var tr []string
	nclients := 1 + rng.Intn(3)
	cstop := make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(cstop) }) }
	for ci := 0; ci < nclients; ci++ {
		crng := rand.New(rand.NewSource(seed*10 + int64(ci)))
		seekP := 0.2 + 0.5*crng.Float64()
		cwg.Add(1)
		go func(ci int) {
			defer cwg.Done()
			time.Sleep(time.Duration(crng.Intn(300)) * time.Millisecond)
			for {
				select {
				case <-cstop:
					return
				default:
				}
				seek := crng.Float64() < seekP
				r, from := "", 0
				if seek {
					from = 20000 + crng.Intn(79000)
					r = fmt.Sprintf("bytes=%d-", from)
				}
				lim := 2*s.OpenLimit + 3*s.Stall // generous: ends by itself
				abandon := crng.Intn(4) == 0
				if abandon {
					lim = time.Duration(100+crng.Intn(2000)) * time.Millisecond
				}
				ctx, c := context.WithTimeout(context.Background(), lim)
				go func() {
					select {
					case <-cstop:
						c()
					case <-ctx.Done():
					}
				}()
				if !seek {
					fromZero.Add(1)
				}
				st0 := time.Now()
				// cut-for-no-reason check needs the marks seen during the request
				s.mu.Lock()
				p := s.plays[key]
				fail0, nbad0 := 0, 0
				if p != nil {
					fail0, nbad0 = p.failures, len(p.bad)
				}
				s.mu.Unlock()
				code, body := zlPlay(s, ctx, r)
				cancelled := ctx.Err() != nil
				c()
				s.mu.Lock()
				p = s.plays[key]
				fail1, nbad1 := 0, 0
				if p != nil {
					fail1, nbad1 = p.failures, len(p.bad)
				}
				s.mu.Unlock()
				full := len(body) == int(zfile.Size)-from
				if (code == 200 || code == 206) && !bytes.Equal(body, data[from:from+len(body)]) {
					addv("client %d: bytes of a %d response are not the file's", ci, code)
				}
				if !seek && code == 200 && full {
					if success.CompareAndSwap(false, true) {
						successReq.Store(fromZero.Load())
					}
					tmu.Lock()
					tr = append(tr, fmt.Sprintf("c%d full@%v", ci, time.Since(t0).Round(10*time.Millisecond)))
					tmu.Unlock()
					finish()
					return
				}
				short := (code == 200 || code == 206) && !full && len(body) > 0
				if short && !cancelled && fail0 == 0 && fail1 == 0 && nbad0 == 0 && nbad1 == 0 {
					vmu.Lock()
					cuts = append(cuts, fmt.Sprintf("client %d seek=%v from %d: %d bytes then cut at %v with nobody judged", ci, seek, from, len(body), time.Since(st0).Round(10*time.Millisecond)))
					vmu.Unlock()
				}
				tmu.Lock()
				tr = append(tr, fmt.Sprintf("c%d seek=%v from=%d %d/%d (%v) ab=%v", ci, seek, from, code, len(body), time.Since(st0).Round(10*time.Millisecond), abandon))
				tmu.Unlock()
				select {
				case <-cstop:
					return
				case <-time.After(time.Duration(100+crng.Intn(150)) * time.Millisecond):
				}
			}
		}(ci)
	}
	for time.Since(t0) < budget && !success.Load() {
		time.Sleep(20 * time.Millisecond)
	}
	end := time.Now()
	finish()
	cwg.Wait()
	close(done)
	mon.Wait()
	close(stop)
	wwg.Wait()
	s.mu.Lock()
	p := s.plays[key]
	failures := 0
	if p != nil {
		failures = p.failures
	}
	s.mu.Unlock()
	// per-user asked count within passes: total <= passEnds+1 (busy repeats do not occur here)
	for u, n := range dls {
		if n > passEnds+1 {
			addv("%s asked %d times in %d pass ends", u, n, passEnds)
		}
	}
	for _, c := range cuts {
		addv("%s", c)
	}
	if live && !success.Load() {
		addv("liveness: a reliable deliverer exists but nobody got the file in %v (budget %v)", end.Sub(t0).Round(10*time.Millisecond), budget)
	}
	if !success.Load() {
		// dead-after-bytes users must have been judged
		for _, u := range users {
			if u.kind == "dier" && u.wrote.Load() > 0 && dls[u.name] > 0 {
				last := time.Unix(0, u.last.Load())
				at, judged := badAt[u.name]
				if judged {
					if d := at.Sub(last); d > s.Stall+s.OpenLimit+1500*time.Millisecond {
						addv("%s judged %v after its last byte (want about Stall+open)", u.name, d.Round(10*time.Millisecond))
					}
				} else if end.Sub(last) > s.Stall+s.OpenLimit+1500*time.Millisecond && failures >= 0 {
					addv("%s died after bytes %v before the end and was never judged", u.name, end.Sub(last).Round(10*time.Millisecond))
				}
			}
		}
	}
	var desc []string
	for _, n := range append(names, "z") {
		u := users[n]
		desc = append(desc, fmt.Sprintf("%s=%s/dl%d/w%d", n, u.kind, dls[n], u.wrote.Load()))
	}
	tmu.Lock()
	trace = fmt.Sprintf("seed %d live=%v hasReliable=%v finds=%v users[%s] passEnds=%d failures=%d searches=%d success=%v reqs(from0)=%d\n    %s", seed, live, hasReliable, finds, strings.Join(desc, " "), passEnds, failures, searches.Load(), success.Load(), successReq.Load(), strings.Join(tr, "\n    "))
	tmu.Unlock()
	return
}

func zlSeeds(t *testing.T, from, n int64, live bool) {
	base := runtime.NumGoroutine()
	var mu sync.Mutex
	bad := 0
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for sd := from; sd < from+n; sd++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(sd int64) {
			defer wg.Done()
			defer func() { <-sem }()
			v, tr := zlRun(sd, live)
			if len(v) > 0 {
				mu.Lock()
				bad++
				t.Logf("VIOLATION %v\n   %s", v, tr)
				mu.Unlock()
			}
		}(sd)
	}
	wg.Wait()
	time.Sleep(2 * time.Second)
	if after := runtime.NumGoroutine(); after > base+3 {
		buf := make([]byte, 1<<20)
		m := runtime.Stack(buf, true)
		t.Errorf("goroutines %d -> %d\n%s", base, after, buf[:m])
	}
	if bad > 0 {
		t.Errorf("%d of %d seeds violated", bad, n)
	}
}

func zlN() int64 {
	n := modelSeeds()
	if v := os.Getenv("ZLN"); v != "" {
		fmt.Sscan(v, &n)
	}
	return n
}

func TestZLModelSafety(t *testing.T) { zlSeeds(t, 90000, zlN(), false) }
func TestZLModelLive(t *testing.T)   { zlSeeds(t, 95000, zlN(), true) }

func TestZLOne(t *testing.T) {
	v := os.Getenv("ZSEED")
	if v == "" {
		t.Skip()
	}
	var seed int64
	fmt.Sscan(v, &seed)
	log.SetOutput(os.Stdout)
	defer log.SetOutput(io.Discard)
	viol, tr := zlRun(seed, os.Getenv("ZLIVE") != "")
	t.Logf("%v\n%s", viol, tr)
}
