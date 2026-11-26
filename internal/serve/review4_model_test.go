package serve

import (
	"context"
	"errors"
	"fmt"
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

	"math/rand"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// ---- independent model (review-d) ----

type zemode string

const (
	emDeliver  zemode = "deliver"
	emRefuse   zemode = "refuse"
	emNotEnq   zemode = "notenq"
	emSilent   zemode = "silent" // accepts, no record change
	emRejected zemode = "rejected"
	emErrored  zemode = "errored"
	emTimedOut zemode = "timedout"
	emQueued   zemode = "queued"
	emStuck    zemode = "stuck"
	emHalf     zemode = "half"
	emHalfErr  zemode = "halferr"
	emUnreach  zemode = "unreach"
)

type zerec struct {
	state string
	bytes int64
	at    time.Time
}

type zeuser struct {
	name   string
	script []zemode
	n      int
	rec    *zerec
	slowDL time.Duration
}

type zedl struct {
	user   string
	at     time.Time
	real   time.Time
	key    string
	cool   bool
	failed bool // slskd's own failure: not counted
	mode   zemode
	seq    int
	deliv  int64
	fail   int
}

type zeobs struct {
	fail, ndl int
	deliv     int64
	what      string
}

type zefake struct {
	mu             sync.Mutex
	t              *testing.T
	s              *Server
	clk            *zclock
	inc            string
	down           string
	users          map[string]*zeuser
	size           int64
	data           []byte
	dls            []*zedl
	wg             sync.WaitGroup
	done           chan struct{}
	deliv          atomic.Int64
	active         atomic.Int32
	viol           []string
	trace          []string
	remote         string
	slowTr         time.Duration
	pkey           string
	cancelHalfRecv bool
	obs            []zeobs
	live           bool
	trErr          bool
}

func (f *zefake) tr(format string, a ...any) {
	f.mu.Lock()
	f.trace = append(f.trace, fmt.Sprintf("%s [%s] %s", time.Now().Format("05.000"), f.clk.now().Sub(zbase).Round(time.Millisecond), fmt.Sprintf(format, a...)))
	f.mu.Unlock()
}

func (f *zefake) violate(format string, a ...any) {
	f.mu.Lock()
	f.viol = append(f.viol, fmt.Sprintf("[%s] %s", f.clk.now().Sub(zbase).Round(time.Millisecond), fmt.Sprintf(format, a...)))
	f.mu.Unlock()
}

func (f *zefake) partialPath(user string) string {
	return filepath.Join(f.inc, user, "Album", "01 Song.flac")
}
func (f *zefake) finalPath() string { return filepath.Join(f.down, "Album", "01 Song.flac") }

func (f *zefake) Download(ctx context.Context, user, filename string, size int64) error {
	d := &zedl{user: user, at: f.clk.now(), real: time.Now()}
	// state of the play at the call
	f.s.mu.Lock()
	if p := f.s.plays[f.pkey]; p != nil {
		d.key = fmt.Sprintf("%d/%d", p.failures, p.coolUntil.UnixNano())
		d.cool = f.clk.now().Before(p.coolUntil)
		d.fail = p.failures
	}
	d.deliv = f.deliv.Load()
	f.mu.Lock()
	d.seq = len(f.dls)
	f.dls = append(f.dls, d)
	f.obs = append(f.obs, zeobs{d.fail, len(f.dls), d.deliv, "Download to " + user})
	f.mu.Unlock()
	f.s.mu.Unlock()
	f.mu.Lock()
	u := f.users[user]
	if u == nil {
		f.mu.Unlock()
		return errors.New("no such user")
	}
	if rand.Intn(8) == 0 {
		d.failed = true
		f.mu.Unlock()
		f.tr("Download #%d to %s -> ErrBusy", len(f.dls), user)
		return fmt.Errorf("slskd answered 429: %w", slskd.ErrBusy)
	}
	mode := u.script[u.n%len(u.script)]
	u.n++
	if f.live && mode == emUnreach && u.n > 2 {
		mode = emRefuse
	}
	d.mode = mode
	slow := u.slowDL
	f.mu.Unlock()
	f.tr("Download #%d to %s key=%s cool=%v mode=%s", len(f.dls), user, d.key, d.cool, mode)
	if d.cool {
		f.violate("(a) Download to %s during cool-down (key %s)", user, d.key)
	}
	if slow > 0 {
		select {
		case <-ctx.Done():
			// half the time slskd got it anyway
			if !f.cancelHalfRecv {
				return ctx.Err()
			}
			return ctx.Err()
		case <-time.After(slow):
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch mode {
	case emRefuse:
		return errors.New("slskd answered 500: refused")
	case emNotEnq:
		return fmt.Errorf("%w from %s", slskd.ErrNotEnqueued, user)
	case emUnreach:
		d.failed = true
		return fmt.Errorf("%w: down", slskd.ErrUnreachable)
	}
	now := f.clk.now()
	f.mu.Lock()
	switch mode {
	case emSilent:
	case emRejected:
		u.rec = &zerec{"Completed, Rejected", 0, now}
	case emErrored:
		u.rec = &zerec{"Completed, Errored", 0, now}
	case emTimedOut:
		u.rec = &zerec{"Completed, TimedOut", 0, now}
	case emQueued:
		u.rec = &zerec{"Queued, Remotely", 0, now}
	case emStuck:
		u.rec = &zerec{"InProgress", 4096, now}
	case emDeliver, emHalf, emHalfErr:
		u.rec = &zerec{"Queued, Locally", 0, now}
	}
	rec := u.rec
	f.mu.Unlock()
	if mode == emDeliver || mode == emHalf || mode == emHalfErr {
		f.wg.Add(1)
		f.active.Add(1)
		go f.write(u, rec, mode)
	}
	if mode != emSilent || true {
		switch rand.Intn(12) {
		case 0: // slskd received it; the caller's context ends first
			f.tr("Download to %s received, then cut by context", user)
			select {
			case <-ctx.Done():
			case <-time.After(300 * time.Millisecond):
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w: %w", slskd.ErrUnreachable, context.DeadlineExceeded)
		case 1: // client timeout after slskd took it
			f.tr("Download to %s received, then client timeout", user)
			time.Sleep(20 * time.Millisecond)
			return fmt.Errorf("%w: %w", slskd.ErrUnreachable, context.DeadlineExceeded)
		}
	}
	return nil
}

// write delivers gradually into the incomplete folder, then moves to downloads.
func (f *zefake) write(u *zeuser, rec *zerec, mode zemode) {
	defer f.wg.Done()
	defer f.active.Add(-1)
	pp := f.partialPath(u.name)
	sleep := func(d time.Duration) bool {
		select {
		case <-f.done:
			return false
		case <-time.After(d):
			return true
		}
	}
	if !sleep(time.Duration(5+rand.Intn(15)) * time.Millisecond) {
		return
	}
	_ = os.MkdirAll(filepath.Dir(pp), 0o755)
	var off int64
	if st, err := os.Stat(pp); err == nil {
		off = st.Size() // resume
	}
	fh, err := os.OpenFile(pp, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	limit := f.size
	if mode == emHalf || mode == emHalfErr {
		limit = f.size / 2
	}
	chunk := f.size / 10
	f.mu.Lock()
	u.rec.state = "InProgress"
	f.mu.Unlock()
	for off < limit {
		n := chunk
		if off+n > limit {
			n = limit - off
		}
		if _, err := fh.WriteAt(f.data[off:off+n], off); err != nil {
			break
		}
		off += n
		f.deliv.Add(1)
		f.mu.Lock()
		if u.rec == rec {
			rec.bytes = off
		}
		f.mu.Unlock()
		if !sleep(time.Duration(10+rand.Intn(20)) * time.Millisecond) {
			fh.Close()
			return
		}
	}
	fh.Close()
	f.mu.Lock()
	if mode == emHalfErr && u.rec == rec {
		rec.state = "Completed, Errored"
	}
	f.mu.Unlock()
	if mode != emDeliver {
		return
	}
	_ = os.MkdirAll(filepath.Dir(f.finalPath()), 0o755)
	if err := os.Rename(pp, f.finalPath()); err == nil {
		f.mu.Lock()
		if u.rec == rec {
			rec.state = "Completed, Succeeded"
			rec.bytes = f.size
		}
		f.mu.Unlock()
	}
}

func (f *zefake) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	if f.slowTr > 0 {
		select {
		case <-ctx.Done():
			return slskd.Transfer{}, false, ctx.Err()
		case <-time.After(f.slowTr):
		}
	}
	if f.trErr && rand.Intn(8) == 0 {
		return slskd.Transfer{}, false, errors.New("slskd unreadable")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.users[user]
	if u == nil || u.rec == nil {
		return slskd.Transfer{}, false, nil
	}
	return slskd.Transfer{Filename: filename, State: u.rec.state, BytesTransferred: u.rec.bytes, Size: f.size}, true, nil
}

type zecfg struct {
	nsrc     int
	rescue   int // 0 none, 1 finds nothing, 2 finds reliable deliverer, 3 blocks until ctx
	reliable int // index of the always-delivering user, -1 none
	slowTr   bool
}

func zescript(rng *rand.Rand, allowDeliver bool) []zemode {
	all := []zemode{emRefuse, emNotEnq, emSilent, emRejected, emErrored, emTimedOut, emQueued, emStuck, emHalf, emHalfErr, emUnreach}
	n := 1 + rng.Intn(2)
	var out []zemode
	for i := 0; i < n; i++ {
		if allowDeliver && rng.Intn(4) == 0 {
			out = append(out, emDeliver)
		} else {
			out = append(out, all[rng.Intn(len(all))])
		}
	}
	return out
}

type zeres struct {
	seed  int64
	viol  []string
	trace []string
}

func zerun(seed int64, live bool) zeres {
	rng := rand.New(rand.NewSource(seed))
	root, _ := os.MkdirTemp("", "zd")
	defer os.RemoveAll(root)
	f := &zefake{clk: &zclock{}, inc: filepath.Join(root, "inc"), down: filepath.Join(root, "down"), users: map[string]*zeuser{}, size: zfile.Size, done: make(chan struct{}), remote: zremote}
	f.live = live
	f.data = zdata(zfile.Size)
	os.MkdirAll(f.inc, 0o755)
	os.MkdirAll(f.down, 0o755)
	nsrc := 1 + rng.Intn(4)
	names := []string{}
	for i := 0; i < nsrc; i++ {
		names = append(names, fmt.Sprintf("u%d", i))
	}
	reliable := -1
	if live && rng.Intn(3) != 0 {
		reliable = rng.Intn(nsrc)
	}
	rescue := rng.Intn(4)
	if live && reliable < 0 {
		rescue = 2 // the deliverer is only found by the rescue
	}
	for i, n := range names {
		u := &zeuser{name: n, script: zescript(rng, true)}
		if i == reliable {
			u.script = []zemode{emDeliver}
		} else if live {
			// non-reliable users: no accidental delivery needed
		}
		if rng.Intn(4) == 0 {
			u.slowDL = time.Duration(rng.Intn(60)) * time.Millisecond
		}
		// stale record from an earlier attempt
		switch rng.Intn(5) {
		case 0:
			u.rec = &zerec{"Completed, Rejected", 0, zbase.Add(-time.Hour)}
		case 1:
			u.rec = &zerec{"Completed, Errored", 0, zbase.Add(-time.Hour)}
		case 2:
			u.rec = &zerec{"Completed, Succeeded", f.size, zbase.Add(-time.Hour)}
		case 3:
			u.rec = &zerec{"InProgress", 5000, zbase.Add(-time.Hour)}
		}
		// stale partial (correct prefix)
		if rng.Intn(4) == 0 {
			pp := f.partialPath(n)
			os.MkdirAll(filepath.Dir(pp), 0o755)
			k := int64(rng.Intn(3)) * 1000
			os.WriteFile(pp, f.data[:k], 0o644)
		}
		f.users[n] = u
	}
	f.slowTr = 0
	if rng.Intn(5) == 0 {
		f.slowTr = time.Duration(rng.Intn(30)) * time.Millisecond
	}
	if rng.Intn(8) == 0 {
		f.slowTr = time.Duration(100+rng.Intn(250)) * time.Millisecond
	}
	f.trErr = rng.Intn(3) == 0
	srv := &Server{
		Daemon:        func() Daemon { return f },
		DownloadsDir:  func() string { return f.down },
		IncompleteDir: func() string { return f.inc },
		Stall:         500 * time.Millisecond, Poll: 5 * time.Millisecond, OpenLimit: 400 * time.Millisecond,
		RescueWait: 150 * time.Millisecond, BusyWait: 5 * time.Millisecond,
		now: f.clk.now,
	}
	f.s = srv
	f.pkey = names[0] + "\x00" + zremote
	if nsrc > 1 {
		srv.Alternates = func(user string, file library.File) []Source {
			var out []Source
			for _, n := range names[1:] {
				out = append(out, Source{User: n, File: file})
			}
			return out
		}
	}
	rescued := atomic.Int32{}
	switch rescue {
	case 1:
		srv.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			time.Sleep(time.Duration(rand.Intn(10)) * time.Millisecond)
			return nil, nil
		}
	case 2:
		f.users["rescued"] = &zeuser{name: "rescued", script: []zemode{emDeliver}}
		if !live {
			f.users["rescued"].script = zescript(rng, true)
		}
		var rmu sync.Mutex
		srv.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			rescued.Add(1)
			rmu.Lock()
			d := time.Duration(rand.Intn(40)) * time.Millisecond
			rmu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(d):
			}
			return []Source{{User: "rescued", File: file}}, nil
		}
	case 3:
		srv.Rescue = func(ctx context.Context, file library.File) ([]Source, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}
	zrescueUsed := rescue
	_ = zrescueUsed

	// clock runs while requests run
	stopClock := make(chan struct{})
	var clkWG sync.WaitGroup
	clkWG.Add(1)
	go func() {
		defer clkWG.Done()
		tk := time.NewTicker(25 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stopClock:
				return
			case <-tk.C:
				f.clk.advance(time.Second)
			}
		}
	}()
	var reqs sync.WaitGroup
	bodyBad := atomic.Int32{}
	play := func(ctx context.Context, rangeH string) (int, []byte, int64, int64) {
		r := httptest.NewRequest(http.MethodGet, "/play", nil).WithContext(ctx)
		if rangeH != "" {
			r.Header.Set("Range", rangeH)
		}
		w := httptest.NewRecorder()
		srv.Play(w, r, names[0], zfile)
		st := w.Code
		body := w.Body.Bytes()
		a, b := int64(0), zfile.Size-1
		if st == 206 {
			var x, y, z int64
			fmt.Sscanf(w.Header().Get("Content-Range"), "bytes %d-%d/%d", &x, &y, &z)
			a, b = x, y
		}
		if st == 200 || st == 206 {
			exp := f.data[a : b+1]
			if len(body) > len(exp) || string(body) != string(exp[:len(body)]) {
				bodyBad.Add(1)
				f.violate("(c) body of %d bytes (status %d range %q) differs from the file", len(body), st, rangeH)
			}
		}
		return st, body, a, b
	}
	// random noise rounds
	rounds := 3 + rng.Intn(6)
	for r := 0; r < rounds; r++ {
		k := 1 + rng.Intn(4)
		type spec struct {
			kind int
			to   time.Duration
			rng  string
		}
		var specs []spec
		for i := 0; i < k; i++ {
			sp := spec{kind: rng.Intn(5), to: time.Duration(30+rng.Intn(600)) * time.Millisecond}
			if rng.Intn(3) == 0 {
				sp.rng = fmt.Sprintf("bytes=%d-", rng.Intn(int(zfile.Size)))
			}
			specs = append(specs, sp)
		}
		f.tr("round %d: %d requests", r, k)
		for i, sp := range specs {
			reqs.Add(1)
			go func(i int, sp spec) {
				defer reqs.Done()
				time.Sleep(time.Duration(rand.Intn(80)) * time.Millisecond)
				ctx, cancel := context.WithTimeout(context.Background(), sp.to)
				defer cancel()
				switch sp.kind {
				case 0:
					err := srv.Start(ctx, names[0], zfile)
					f.tr("Start(%v) -> %v", sp.to, err)
				case 1:
					srv.Cooling(names[0], zfile)
				default:
					st, body, _, _ := play(ctx, sp.rng)
					f.tr("Play(%v %q) -> %d len %d", sp.to, sp.rng, st, len(body))
				}
			}(i, sp)
		}
		reqs.Wait()
		f.observe("round end")
		switch rng.Intn(5) {
		case 0:
			f.jump(11 * time.Minute)
		case 1:
			f.clk.advance(61 * time.Second)
		case 2:
			f.clk.advance(5 * time.Second)
		}
	}
	// liveness
	if live && f.deliverReachable(reliable, rescue) {
		K := nsrc + 4
		ok := false
		for i := 0; i < K; i++ {
			rangeH := ""
			if i%2 == 1 {
				rangeH = "bytes=1234-"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			st, body, a, b := play(ctx, rangeH)
			cancel()
			f.tr("live play %d -> %d len %d", i, st, len(body))
			if (st == 200 || st == 206) && int64(len(body)) == b-a+1 {
				ok = true
				break
			}
			f.jump(11 * time.Minute)
		}
		if !ok {
			f.violate("(c) liveness: reliable deliverer (idx %d rescue %d) but no full play in %d requests", reliable, rescue, K)
		}
	}
	close(stopClock)
	clkWG.Wait()
	close(f.done)
	f.wg.Wait()
	f.observe("end")
	f.mu.Lock()
	cum := make([]int, len(f.dls)+1)
	for i, d := range f.dls {
		cum[i+1] = cum[i]
		if !d.failed {
			cum[i+1]++
		}
	}
	rises := 0
	for i := 1; i < len(f.obs); i++ {
		if f.obs[i].fail > f.obs[i-1].fail {
			rises += f.obs[i].fail - f.obs[i-1].fail
		}
	}
	if rises > cum[len(f.dls)] {
		f.viol = append(f.viol, fmt.Sprintf("(e2) failures rose %d times in total with only %d real Downloads", rises, cum[len(f.dls)]))
	}
	for i := range f.obs {
		for j := i + 1; j < len(f.obs); j++ {
			a, b := f.obs[i], f.obs[j]
			if b.fail > a.fail && b.fail-a.fail > cum[b.ndl]-cum[a.ndl]+1 {
				f.viol = append(f.viol, fmt.Sprintf("(e) failures %d -> %d (%s .. %s) with only %d Downloads between", a.fail, b.fail, a.what, b.what, b.ndl-a.ndl))
				break
			}
		}
	}
	lastUp := 0
	for i := 1; i < len(f.obs); i++ {
		a, b := f.obs[i-1], f.obs[i]
		if b.fail > a.fail {
			lastUp = i
		}
		if b.fail < a.fail && b.fail != 0 {
			f.viol = append(f.viol, fmt.Sprintf("(d) failures fell %d -> %d at %s", a.fail, b.fail, b.what))
		}
		if b.fail == 0 && a.fail > 0 && b.deliv == f.obs[lastUp].deliv {
			f.viol = append(f.viol, fmt.Sprintf("(d) failures reset %d -> 0 at %s with no delivery since they rose (obs %d)", a.fail, b.what, lastUp))
		}
	}
	f.mu.Unlock()
	// (b) per-user per-pass
	f.mu.Lock()
	seen := map[string]*zedl{}
	for _, d := range f.dls {
		if d.failed || d.mode == emUnreach {
			continue
		}
		k := d.user + "|" + d.key
		if prev, ok := seen[k]; ok && (d.at.Sub(prev.at) >= 10*time.Minute || d.deliv != prev.deliv) {
			f.trace = append(f.trace, "note: re-ask after 10 min of started (left alone): "+k)
			seen[k] = d
		} else if ok {
			f.viol = append(f.viol, fmt.Sprintf("(b) second Download to %s in pass %s (first at %s, second at %s)", d.user, d.key, prev.at.Sub(zbase), d.at.Sub(zbase)))
		} else {
			seen[k] = d
		}
	}
	f.mu.Unlock()
	return zeres{seed: seed, viol: f.viol, trace: f.trace}
}

func (f *zefake) observe(what string) {
	f.s.mu.Lock()
	fail := 0
	if p := f.s.plays[f.pkey]; p != nil {
		fail = p.failures
	}
	dv := f.deliv.Load()
	f.mu.Lock()
	f.obs = append(f.obs, zeobs{fail, len(f.dls), dv, what})
	f.mu.Unlock()
	f.s.mu.Unlock()
}

func (f *zefake) jump(d time.Duration) {
	if d >= 10*time.Minute {
		for i := 0; i < 400 && f.active.Load() > 0; i++ {
			time.Sleep(5 * time.Millisecond)
		}
	}
	f.clk.advance(d)
}

func (f *zefake) deliverReachable(reliable, rescue int) bool {
	return reliable >= 0 || rescue == 2
}

func zeseeds(t *testing.T, from, n int64, live bool) {
	base := runtime.NumGoroutine()
	var mu sync.Mutex
	bad := 0
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for s := from; s < from+n; s++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(s int64) {
			defer wg.Done()
			defer func() { <-sem }()
			r := zerun(s, live)
			if len(r.viol) > 0 {
				mu.Lock()
				bad++
				var b strings.Builder
				fmt.Fprintf(&b, "SEED %d live=%v violations:\n", s, live)
				for _, v := range r.viol {
					b.WriteString("  " + v + "\n")
				}
				if len(r.trace) > 60 {
					r.trace = r.trace[len(r.trace)-60:]
				}
				b.WriteString("  trace(last):\n    " + strings.Join(r.trace, "\n    ") + "\n")
				t.Log(b.String())
				mu.Unlock()
			}
		}(s)
	}
	wg.Wait()
	time.Sleep(3 * time.Second)
	after := runtime.NumGoroutine()
	if after > base+2 {
		buf := make([]byte, 1<<20)
		n := runtime.Stack(buf, true)
		t.Errorf("(f) goroutines %d -> %d\n%s", base, after, buf[:n])
	}
	if bad > 0 {
		t.Errorf("%d of %d seeds violated", bad, n)
	}
}

func TestZEModelSafety(t *testing.T) { zeseeds(t, 1000, modelSeeds(), false) }
func TestZEModelLive(t *testing.T)   { zeseeds(t, 2000, modelSeeds(), true) }

func TestZEOne(t *testing.T) {
	if os.Getenv("ZSEED") == "" {
		t.Skip("set ZSEED (and ZLIVE=1) to replay one seed with its trace")
	}
	var seed int64
	fmt.Sscan(os.Getenv("ZSEED"), &seed)
	live := os.Getenv("ZLIVE") != ""
	for i := 0; i < 20; i++ {
		r := zerun(seed, live)
		if len(r.viol) > 0 {
			t.Logf("violations %v\n%s", r.viol, strings.Join(r.trace, "\n"))
			return
		}
	}
}

func zerange(t *testing.T, live bool) {
	if os.Getenv("ZFROM") == "" {
		t.Skip("set ZFROM (and ZN) to run another range of seeds")
	}
	var from, n int64 = 5000, 300
	if v := os.Getenv("ZFROM"); v != "" {
		fmt.Sscan(v, &from)
	}
	if v := os.Getenv("ZN"); v != "" {
		fmt.Sscan(v, &n)
	}
	zeseeds(t, from, n, live)
}
func TestZERangeSafety(t *testing.T) { zerange(t, false) }
func TestZERangeLive(t *testing.T)   { zerange(t, true) }
