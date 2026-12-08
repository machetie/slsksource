package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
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

type zclock struct{ off atomic.Int64 }

var zbase = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (c *zclock) now() time.Time          { return zbase.Add(time.Duration(c.off.Load())) }
func (c *zclock) advance(d time.Duration) { c.off.Add(int64(d)) }

type zmode string

const (
	mDeliver  zmode = "deliver"
	mRefuse   zmode = "refuse"
	mNotEnq   zmode = "notenq"
	mSilent   zmode = "silent" // accepts, no record change
	mRejected zmode = "rejected"
	mErrored  zmode = "errored"
	mTimedOut zmode = "timedout"
	mQueued   zmode = "queued"
	mStuck    zmode = "stuck"
	mHalf     zmode = "half"
	mHalfErr  zmode = "halferr"
	mUnreach  zmode = "unreach"
)

type zrec struct {
	state string
	bytes int64
	at    time.Time
}

type zuser struct {
	name   string
	script []zmode
	n      int
	rec    *zrec
	slowDL time.Duration
}

type zdl struct {
	user   string
	at     time.Time
	real   time.Time
	key    string
	cool   bool
	failed bool // slskd's own failure: not counted
	mode   zmode
	seq    int
	deliv  int64
	fail   int
}

type zobs struct {
	fail, ndl int
	deliv     int64
	what      string
}

type zfake struct {
	mu             sync.Mutex
	t              *testing.T
	s              *Server
	clk            *zclock
	inc            string
	down           string
	users          map[string]*zuser
	size           int64
	data           []byte
	dls            []*zdl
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
	obs            []zobs
	live           bool
}

func (f *zfake) tr(format string, a ...any) {
	f.mu.Lock()
	f.trace = append(f.trace, fmt.Sprintf("%s [%s] %s", time.Now().Format("05.000"), f.clk.now().Sub(zbase).Round(time.Millisecond), fmt.Sprintf(format, a...)))
	f.mu.Unlock()
}

func (f *zfake) violate(format string, a ...any) {
	f.mu.Lock()
	f.viol = append(f.viol, fmt.Sprintf("[%s] %s", f.clk.now().Sub(zbase).Round(time.Millisecond), fmt.Sprintf(format, a...)))
	f.mu.Unlock()
}

func zdata(n int64) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte((i*7 + i/251) % 253)
	}
	return b
}

func (f *zfake) partialPath(user string) string {
	return filepath.Join(f.inc, user, "Album", "01 Song.flac")
}
func (f *zfake) finalPath() string { return filepath.Join(f.down, "Album", "01 Song.flac") }

func (f *zfake) Download(ctx context.Context, user, filename string, size int64) error {
	d := &zdl{user: user, at: f.clk.now(), real: time.Now()}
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
	f.obs = append(f.obs, zobs{d.fail, len(f.dls), d.deliv, "Download to " + user})
	f.mu.Unlock()
	f.s.mu.Unlock()
	f.mu.Lock()
	u := f.users[user]
	if u == nil {
		f.mu.Unlock()
		return errors.New("no such user")
	}
	mode := u.script[u.n%len(u.script)]
	u.n++
	if f.live && mode == mUnreach && u.n > 2 {
		mode = mRefuse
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
	case mRefuse:
		return errors.New("slskd answered 500: refused")
	case mNotEnq:
		return fmt.Errorf("%w from %s", slskd.ErrNotEnqueued, user)
	case mUnreach:
		d.failed = true
		return fmt.Errorf("%w: down", slskd.ErrUnreachable)
	}
	now := f.clk.now()
	f.mu.Lock()
	switch mode {
	case mSilent:
	case mRejected:
		u.rec = &zrec{"Completed, Rejected", 0, now}
	case mErrored:
		u.rec = &zrec{"Completed, Errored", 0, now}
	case mTimedOut:
		u.rec = &zrec{"Completed, TimedOut", 0, now}
	case mQueued:
		u.rec = &zrec{"Queued, Remotely", 0, now}
	case mStuck:
		u.rec = &zrec{"InProgress", 4096, now}
	case mDeliver, mHalf, mHalfErr:
		u.rec = &zrec{"Queued, Locally", 0, now}
	}
	rec := u.rec
	f.mu.Unlock()
	if mode == mDeliver || mode == mHalf || mode == mHalfErr {
		f.wg.Add(1)
		f.active.Add(1)
		go f.write(u, rec, mode)
	}
	return nil
}

// write delivers gradually into the incomplete folder, then moves to downloads.
func (f *zfake) write(u *zuser, rec *zrec, mode zmode) {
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
	if mode == mHalf || mode == mHalfErr {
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
	if mode == mHalfErr && u.rec == rec {
		rec.state = "Completed, Errored"
	}
	f.mu.Unlock()
	if mode != mDeliver {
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

func (f *zfake) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	if f.slowTr > 0 {
		select {
		case <-ctx.Done():
			return slskd.Transfer{}, false, ctx.Err()
		case <-time.After(f.slowTr):
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.users[user]
	if u == nil || u.rec == nil {
		return slskd.Transfer{}, false, nil
	}
	return slskd.Transfer{Filename: filename, State: u.rec.state, BytesTransferred: u.rec.bytes, Size: f.size}, true, nil
}

type zcfg struct {
	nsrc     int
	rescue   int // 0 none, 1 finds nothing, 2 finds reliable deliverer, 3 blocks until ctx
	reliable int // index of the always-delivering user, -1 none
	slowTr   bool
}

func zscript(rng *rand.Rand, allowDeliver bool) []zmode {
	all := []zmode{mRefuse, mNotEnq, mSilent, mRejected, mErrored, mTimedOut, mQueued, mStuck, mHalf, mHalfErr, mUnreach}
	n := 1 + rng.Intn(2)
	var out []zmode
	for i := 0; i < n; i++ {
		if allowDeliver && rng.Intn(4) == 0 {
			out = append(out, mDeliver)
		} else {
			out = append(out, all[rng.Intn(len(all))])
		}
	}
	return out
}

type zres struct {
	seed  int64
	viol  []string
	trace []string
}

var zremote = `Music\Album\01 Song.flac`
var zfile = library.File{Path: "01 Song.flac", Remote: zremote, Size: 100_000}

func zrun(seed int64, live bool) zres {
	rng := rand.New(rand.NewSource(seed))
	root, _ := os.MkdirTemp("", "zd")
	defer os.RemoveAll(root)
	f := &zfake{clk: &zclock{}, inc: filepath.Join(root, "inc"), down: filepath.Join(root, "down"), users: map[string]*zuser{}, size: zfile.Size, done: make(chan struct{}), remote: zremote}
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
		u := &zuser{name: n, script: zscript(rng, true)}
		if i == reliable {
			u.script = []zmode{mDeliver}
		} else if live {
			// non-reliable users: no accidental delivery needed
		}
		if rng.Intn(4) == 0 {
			u.slowDL = time.Duration(rng.Intn(60)) * time.Millisecond
		}
		// stale record from an earlier attempt
		switch rng.Intn(5) {
		case 0:
			u.rec = &zrec{"Completed, Rejected", 0, zbase.Add(-time.Hour)}
		case 1:
			u.rec = &zrec{"Completed, Errored", 0, zbase.Add(-time.Hour)}
		case 2:
			u.rec = &zrec{"Completed, Succeeded", f.size, zbase.Add(-time.Hour)}
		case 3:
			u.rec = &zrec{"InProgress", 5000, zbase.Add(-time.Hour)}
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
		f.users["rescued"] = &zuser{name: "rescued", script: []zmode{mDeliver}}
		if !live {
			f.users["rescued"].script = zscript(rng, true)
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
	for i := range f.obs {
		for j := i + 1; j < len(f.obs); j++ {
			a, b := f.obs[i], f.obs[j]
			if b.fail > a.fail && b.fail-a.fail > b.ndl-a.ndl+1 {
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
	seen := map[string]*zdl{}
	for _, d := range f.dls {
		if d.failed || d.mode == mUnreach {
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
	return zres{seed: seed, viol: f.viol, trace: f.trace}
}

func (f *zfake) observe(what string) {
	f.s.mu.Lock()
	fail := 0
	if p := f.s.plays[f.pkey]; p != nil {
		fail = p.failures
	}
	dv := f.deliv.Load()
	f.mu.Lock()
	f.obs = append(f.obs, zobs{fail, len(f.dls), dv, what})
	f.mu.Unlock()
	f.s.mu.Unlock()
}

func (f *zfake) jump(d time.Duration) {
	if d >= 10*time.Minute {
		for i := 0; i < 400 && f.active.Load() > 0; i++ {
			time.Sleep(5 * time.Millisecond)
		}
	}
	f.clk.advance(d)
}

func (f *zfake) deliverReachable(reliable, rescue int) bool {
	return reliable >= 0 || rescue == 2
}

func zseeds(t *testing.T, from, n int64, live bool) {
	base := runtime.NumGoroutine()
	var mu sync.Mutex
	bad := 0
	sem := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for s := from; s < from+n; s++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(s int64) {
			defer wg.Done()
			defer func() { <-sem }()
			r := zrun(s, live)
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

// modelSeeds is how many seeds each model test runs: 30 by default (about
// ten seconds each), more with SLSKSOURCE_MODEL_SEEDS, as before a release.
func modelSeeds() int64 {
	n := int64(30)
	if v := os.Getenv("SLSKSOURCE_MODEL_SEEDS"); v != "" {
		fmt.Sscan(v, &n)
	}
	return n
}

func TestZDModelSafety(t *testing.T) { zseeds(t, 1000, modelSeeds(), false) }
func TestZDModelLive(t *testing.T)   { zseeds(t, 2000, modelSeeds(), true) }

func init() { log.SetOutput(io.Discard) }

func TestZDOne(t *testing.T) {
	if os.Getenv("ZSEED") == "" {
		t.Skip("set ZSEED (and ZLIVE=1) to replay one seed with its trace")
	}
	var seed int64
	fmt.Sscan(os.Getenv("ZSEED"), &seed)
	live := os.Getenv("ZLIVE") != ""
	for i := 0; i < 20; i++ {
		r := zrun(seed, live)
		if len(r.viol) > 0 {
			t.Logf("violations %v\n%s", r.viol, strings.Join(r.trace, "\n"))
			return
		}
	}
}

func zrange(t *testing.T, live bool) {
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
	zseeds(t, from, n, live)
}
func TestZDRangeSafety(t *testing.T) { zrange(t, false) }
func TestZDRangeLive(t *testing.T)   { zrange(t, true) }
