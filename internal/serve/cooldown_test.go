package serve

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// scripted is the fake slskd with a say over what Download answers: errs[i]
// is the answer to the i-th call (nil: accepted); past the end, the last one.
type scripted struct {
	*fakeDaemon
	errs []error
}

func (d *scripted) Download(ctx context.Context, user, filename string, size int64) error {
	d.mu.Lock()
	i := d.downloads
	d.downloads++
	d.asked = append(d.asked, user)
	cb := d.onStart
	d.mu.Unlock()
	if err := d.answer(i); err != nil {
		return err
	}
	if cb != nil {
		go cb() // slskd starts writing the file
	}
	return nil
}

func (d *scripted) answer(i int) error {
	if len(d.errs) == 0 {
		return nil
	}
	return d.errs[min(i, len(d.errs)-1)]
}

func (d *scripted) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.downloads
}

// fakeClock is a clock that only moves when told.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func scriptedServer(t *testing.T, errs ...error) (*Server, *scripted, *fakeClock, string, string) {
	s, d, down, inc := setup(t)
	sd := &scripted{fakeDaemon: d, errs: errs}
	s.Daemon = func() Daemon { return sd }
	clk := newClock()
	s.now = clk.Now
	s.BusyWait = time.Millisecond
	s.ReviveEvery = time.Nanosecond
	return s, sd, clk, down, inc
}

// cooldown is what is left of the file's cool-down.
func cooldown(s *Server, clk *fakeClock) time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.plays {
		return p.coolUntil.Sub(clk.Now())
	}
	return 0
}

func badUsers(s *Server) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, p := range s.plays {
		n += len(p.bad)
	}
	return n
}

func TestAFileWhoseOnlyUploaderFailedIsNotAskedForAgainWhileItCools(t *testing.T) {
	shapes := []struct {
		name  string
		setup func(d *scripted)
	}{
		{"download refused", func(d *scripted) {
			d.errs = []error{errors.New("slskd answered 500 to POST /transfers/downloads/peer: User peer appears to be offline")}
		}},
		{"transfer ends rejected", func(d *scripted) {
			d.states = map[string]string{"peer": "Completed, Rejected"}
		}},
		{"nothing enqueued", func(d *scripted) {
			d.errs = []error{fmt.Errorf("%w from peer: File not found", slskd.ErrNotEnqueued)}
		}},
	}
	for _, sh := range shapes {
		t.Run(sh.name, func(t *testing.T) {
			s, d, _, _, _ := scriptedServer(t)
			s.FirstByte, s.OpenLimit, s.Stall = 5*time.Second, 5*time.Second, 5*time.Second
			sh.setup(d)
			started := time.Now()
			for i := 0; i < 6; i++ {
				if resp, _ := get(t, s, ""); resp.StatusCode != http.StatusBadGateway {
					t.Fatalf("request %d: status %d", i, resp.StatusCode)
				}
			}
			if took := time.Since(started); took > 3*time.Second {
				t.Errorf("a cooling file answers at once: six requests took %s", took)
			}
			if n := d.count(); n != 1 {
				t.Errorf("one Download across six requests, got %d", n)
			}
			// The open path too.
			for i := 0; i < 3; i++ {
				err := s.Start(context.Background(), "peer", track)
				var cool *CoolingError
				if !errors.As(err, &cool) || cool.Reason == "" {
					t.Fatalf("Start while cooling: %v", err)
				}
			}
			if n := d.count(); n != 1 {
				t.Errorf("Start must not ask slskd while cooling, got %d downloads", n)
			}
			if why, ok := s.Cooling("peer", track); !ok || why == "" {
				t.Errorf("Cooling: %q %v", why, ok)
			}
		})
	}
}

func TestTheCoolDownDoublesFromOneMinuteToATenMinuteCapAndExpiryAllowsOneAttempt(t *testing.T) {
	s, d, clk, _, _ := scriptedServer(t, errors.New("slskd answered 500: failed to connect"))
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	ctx := context.Background()
	for i, w := range want {
		if err := s.Start(ctx, "peer", track); err == nil {
			t.Fatalf("failure %d: Start succeeded", i+1)
		}
		if n := d.count(); n != i+1 {
			t.Fatalf("failure %d: %d downloads", i+1, n)
		}
		if got := cooldown(s, clk); got != w {
			t.Fatalf("failure %d: cool-down %s, want %s", i+1, got, w)
		}
		// Just short of the end: still no call; then past it: exactly one.
		clk.Advance(w - time.Second)
		for j := 0; j < 3; j++ {
			_ = s.Start(ctx, "peer", track)
		}
		if n := d.count(); n != i+1 {
			t.Fatalf("failure %d: asked again inside the cool-down (%d downloads)", i+1, n)
		}
		clk.Advance(2 * time.Second)
	}
}

func TestARejectedUploaderCoolsForTenMinutesFromTheFirstTime(t *testing.T) {
	// Only slskd's verdict on the transfer counts: an error text may quote a
	// file name holding any word.
	s, _, clk, _, _ := scriptedServer(t, errors.New(`slskd enqueued nothing from peer: {"filename":"Rejected - Not Shared.flac"}`))
	if err := s.Start(context.Background(), "peer", track); err == nil {
		t.Fatal("no error")
	}
	if got := cooldown(s, clk); got != time.Minute {
		t.Errorf("cool-down %s for a refusal to enqueue", got)
	}
	s2, d2, clk2, _, _ := scriptedServer(t)
	d2.states = map[string]string{"peer": "Completed, Rejected"}
	_, _ = get(t, s2, "")
	if got := cooldown(s2, clk2); got != 10*time.Minute {
		t.Errorf("rejected transfer: cool-down %s", got)
	}
}

func TestBytesArrivingResetTheFailureCount(t *testing.T) {
	s, d, clk, _, inc := scriptedServer(t, errors.New("failed to connect"))
	ctx := context.Background()
	_ = s.Start(ctx, "peer", track)
	clk.Advance(61 * time.Second)
	_ = s.Start(ctx, "peer", track)
	if got := cooldown(s, clk); got != 2*time.Minute {
		t.Fatalf("second failure: %s", got)
	}
	clk.Advance(3 * time.Minute)
	d.errs = nil
	dir := filepath.Join(inc, "peer", "music", "Metallica")
	// The bytes arrive after the attempt began; old ones would not count.
	d.onStart = func() {
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content(), 0o644)
	}
	if resp, body := get(t, s, "bytes=0-99"); resp.StatusCode != http.StatusPartialContent || len(body) != 100 {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	s.mu.Lock()
	for _, p := range s.plays {
		if p.failures != 0 || !p.coolUntil.IsZero() {
			t.Errorf("failures %d, cool until %v", p.failures, p.coolUntil)
		}
	}
	s.mu.Unlock()
	// A later failure starts again from one minute.
	_ = os.Remove(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`))
	clk.Advance(11 * time.Minute) // the download from before is long over
	d.errs = []error{errors.New("failed to connect")}
	_ = s.Start(ctx, "peer", track)
	if got := cooldown(s, clk); got != time.Minute {
		t.Errorf("after a success the cool-down starts over: %s", got)
	}
}

func TestSlskdsOwnTroubleMarksNobodyBadAndStartsNoCoolDown(t *testing.T) {
	for _, base := range []error{slskd.ErrUnreachable, slskd.ErrNotConnected} {
		t.Run(base.Error(), func(t *testing.T) {
			s, d, _, _, _ := scriptedServer(t, fmt.Errorf("slskd answered: %w", base))
			second := library.File{Path: track.Path, Remote: `share\other\03 Bitch ("Rough Mix").flac`, Size: track.Size}
			s.Alternates = func(string, library.File) []Source { return []Source{{User: "second", File: second}} }
			for i := 1; i <= 3; i++ {
				err := s.Start(context.Background(), "peer", track)
				if !errors.Is(err, base) {
					t.Fatalf("Start: %v", err)
				}
				if n := d.count(); n != i {
					t.Fatalf("each request tries slskd again: %d downloads after %d", n, i)
				}
			}
			if n := badUsers(s); n != 0 {
				t.Errorf("%d users marked bad", n)
			}
			if _, ok := s.Cooling("peer", track); ok {
				t.Error("cooling")
			}
			if strings.Join(d.asked, ",") != "peer,peer,peer" {
				t.Errorf("the other user is not asked on slskd's account: %v", d.asked)
			}
		})
	}
}

func TestABusySlskdIsAskedAgainAFewTimes(t *testing.T) {
	busy := fmt.Errorf("slskd answered 429: %w", slskd.ErrBusy)
	s, d, _, _, _ := scriptedServer(t, busy, busy, nil)
	if err := s.Start(context.Background(), "peer", track); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if n := d.count(); n != 3 {
		t.Errorf("two busy answers then success: %d downloads", n)
	}

	s, d, _, _, _ = scriptedServer(t, busy)
	err := s.Start(context.Background(), "peer", track)
	if !errors.Is(err, slskd.ErrBusy) {
		t.Fatalf("still busy: %v", err)
	}
	if n := d.count(); n != 4 {
		t.Errorf("four tries, got %d", n)
	}
	if n := badUsers(s); n != 0 {
		t.Errorf("busy marked %d users bad", n)
	}
	if _, ok := s.Cooling("peer", track); ok {
		t.Error("busy started a cool-down")
	}

	// Waiting between tries ends with the request.
	s, d, _, _, _ = scriptedServer(t, busy)
	s.BusyWait = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	if err := s.Start(ctx, "peer", track); err == nil || time.Since(started) > 2*time.Second {
		t.Errorf("a cancelled request stops waiting: %v after %s", err, time.Since(started))
	}
	if n := d.count(); n != 1 {
		t.Errorf("%d downloads", n)
	}
}

func TestNothingEnqueuedCountsAgainstThatUserAndTheNextIsTried(t *testing.T) {
	s, d, _, _, _ := scriptedServer(t, fmt.Errorf("%w from peer", slskd.ErrNotEnqueued), nil)
	second := library.File{Path: track.Path, Remote: `share\other\03 Bitch ("Rough Mix").flac`, Size: track.Size}
	s.Alternates = func(string, library.File) []Source { return []Source{{User: "second", File: second}} }
	if err := s.Start(context.Background(), "peer", track); err != nil {
		t.Fatal(err)
	}
	if strings.Join(d.asked, ",") != "peer,second" {
		t.Errorf("asked %v", d.asked)
	}
	if n := badUsers(s); n != 1 {
		t.Errorf("bad users: %d", n)
	}
}

func TestAfterTheCoolDownTheUserWhoHasNotFailedIsTriedFirst(t *testing.T) {
	s, d, clk, _, _ := scriptedServer(t, errors.New("failed to connect"))
	second := library.File{Path: track.Path, Remote: `share\other\03 Bitch ("Rough Mix").flac`, Size: track.Size}
	s.Alternates = func(string, library.File) []Source { return []Source{{User: "second", File: second}} }
	ctx := context.Background()
	_ = s.Start(ctx, "peer", track) // both fail
	if n := d.count(); n != 2 {
		t.Fatalf("both users asked once: %d", n)
	}
	// A new, working user turns up in the sources; after the cool-down it goes first.
	s.mu.Lock()
	for _, p := range s.plays {
		p.sources = append(p.sources, Source{User: "third", File: second})
	}
	s.mu.Unlock()
	clk.Advance(2 * time.Minute)
	d.errs = []error{nil}
	if err := s.Start(ctx, "peer", track); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.asked, ","); got != "peer,second,third" {
		t.Errorf("asked %s", got)
	}
}

func TestPlaysNobodyAskedForInAnHourAreDropped(t *testing.T) {
	s, _, clk, _, _ := scriptedServer(t, errors.New("failed to connect"))
	ctx := context.Background()
	other := library.File{Path: "b.flac", Remote: `share\b\b.flac`, Size: 10}
	_ = s.Start(ctx, "peer", track)
	_ = s.Start(ctx, "peer", other)
	size := func() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.plays) }
	if size() != 2 {
		t.Fatalf("%d plays", size())
	}
	clk.Advance(59 * time.Minute)
	_ = s.Start(ctx, "peer", other) // keeps "other" in use; prunes nothing yet
	if size() != 2 {
		t.Errorf("not idle long enough: %d plays", size())
	}
	clk.Advance(2 * time.Minute) // track has been idle 61 minutes
	_ = s.Start(ctx, "peer", other)
	if size() != 1 {
		t.Errorf("the idle play is dropped, the used one kept: %d plays", size())
	}
	// A dropped file simply starts afresh.
	if err := s.Start(ctx, "peer", track); err == nil || size() != 2 {
		t.Errorf("fresh start: %v, %d plays", err, size())
	}
}

func TestAPlayWithARescueRunningOrACoolDownLeftIsNotDropped(t *testing.T) {
	s, _, clk, _, _ := scriptedServer(t)
	ctx := context.Background()
	other := library.File{Path: "b.flac", Remote: `share\b\b.flac`, Size: 10}
	_ = s.Start(ctx, "peer", track)
	_ = s.Start(ctx, "peer", other)
	s.mu.Lock()
	key := "peer\x00" + track.Remote
	s.plays[key].rescuing = make(chan struct{})
	s.plays["peer\x00"+other.Remote].coolUntil = clk.Now().Add(3 * time.Hour)
	s.mu.Unlock()
	clk.Advance(2 * time.Hour)
	_ = s.Start(ctx, "peer", library.File{Path: "c.flac", Remote: `share\c\c.flac`, Size: 10})
	s.mu.Lock()
	n := len(s.plays)
	s.mu.Unlock()
	if n != 3 {
		t.Errorf("rescue and cool-down entries are kept: %d plays", n)
	}
}

// failingWriter is a response whose connection is gone.
type failingWriter struct {
	*httptest.ResponseRecorder
	err error
}

func (w *failingWriter) Write([]byte) (int, error) { return 0, w.err }

// putPartial leaves the whole file where slskd writes a download.
func putPartial(t *testing.T, inc string) {
	t.Helper()
	dir := filepath.Join(inc, "peer", "music", "Metallica")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAListenerThatLeavesIsNotLoggedAndNotBlamedOnTheUploader(t *testing.T) {
	for _, werr := range []error{errors.New("http2: stream closed"), errors.New("write tcp: broken pipe"), errors.New("connection reset by peer")} {
		logs := captureLog(t)
		s, _, _, inc := setup(t)
		putPartial(t, inc)
		w := &failingWriter{ResponseRecorder: httptest.NewRecorder(), err: werr}
		s.Play(w, httptest.NewRequest(http.MethodGet, "/play", nil), "peer", track)
		if strings.Contains(logs.String(), "play ") {
			t.Errorf("%v logged: %s", werr, logs.String())
		}
		if n := badUsers(s); n != 0 || s.failure("peer", track) != "" {
			t.Errorf("%v: uploader blamed", werr)
		}
	}
	// The request context ending explains any write error.
	logs := captureLog(t)
	s, _, _, inc := setup(t)
	putPartial(t, inc)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &failingWriter{ResponseRecorder: httptest.NewRecorder(), err: errors.New("something odd")}
	s.Play(w, httptest.NewRequest(http.MethodGet, "/play", nil).WithContext(ctx), "peer", track)
	if strings.Contains(logs.String(), "play ") {
		t.Errorf("logged after the listener left: %s", logs.String())
	}
	// A write error with a live listener is still worth a line.
	logs = captureLog(t)
	s, _, _, inc = setup(t)
	putPartial(t, inc)
	w = &failingWriter{ResponseRecorder: httptest.NewRecorder(), err: errors.New("disk on fire")}
	s.Play(w, httptest.NewRequest(http.MethodGet, "/play", nil), "peer", track)
	if !strings.Contains(logs.String(), "disk on fire") {
		t.Errorf("a real error is logged: %q", logs.String())
	}
}

func TestParseRange(t *testing.T) {
	cases := []struct {
		h          string
		size       int64
		start, end int64
		kind       rangeKind
	}{
		{"", 10, 0, 0, rangeIgnore},
		{"bytes=0-3", 10, 0, 3, rangePartial},
		{"bytes=2-", 10, 2, 9, rangePartial},
		{"bytes=0-99999", 10, 0, 9, rangePartial},
		{"bytes=-4", 10, 6, 9, rangePartial},
		{"bytes=-99", 10, 0, 9, rangePartial},
		{" bytes=1-1 ", 10, 1, 1, rangePartial},
		{"bytes=-0", 10, 0, 0, rangeRefused},
		{"bytes=10-", 10, 0, 0, rangeRefused},
		{"bytes=10-20", 10, 0, 0, rangeRefused},
		{"bytes=-5", 0, 0, 0, rangeRefused},
		{"bytes=0-", 0, 0, 0, rangeRefused},
		{"bytes=0-0,2-3", 10, 0, 0, rangeIgnore},
		{"items=1-2", 10, 0, 0, rangeIgnore},
		{"bytes=5-3", 10, 0, 0, rangeIgnore},
		{"bytes=abc", 10, 0, 0, rangeIgnore},
		{"bytes=a-b", 10, 0, 0, rangeIgnore},
		{"bytes=-", 10, 0, 0, rangeIgnore},
		{"bytes=+1-2", 10, 0, 0, rangeIgnore},
	}
	for _, c := range cases {
		st, en, kind := rangeFor(c.h, c.size)
		if kind != c.kind || (kind == rangePartial && (st != c.start || en != c.end)) {
			t.Errorf("%q size %d: got %d-%d kind %d, want %d-%d kind %d", c.h, c.size, st, en, kind, c.start, c.end, c.kind)
		}
		st, en, pk := rangeFor(c.h, c.size)
		ok := pk == rangePartial
		if ok != (c.kind == rangePartial) {
			t.Errorf("parseRange %q size %d: ok %v", c.h, c.size, ok)
		}
		if ok && !(0 <= st && st <= en && en < c.size) {
			t.Errorf("parseRange %q size %d: %d-%d out of bounds", c.h, c.size, st, en)
		}
	}
	// Whatever the header, an accepted range lies inside the file.
	for size := int64(0); size < 6; size++ {
		for _, h := range []string{"bytes=-1", "bytes=-5", "bytes=0-", "bytes=0-0", "bytes=3-", "bytes=1-100", "bytes=-0"} {
			if st, en, k := rangeFor(h, size); k == rangePartial && !(0 <= st && st <= en && en < size) {
				t.Errorf("%q size %d: %d-%d", h, size, st, en)
			}
		}
	}
}

func TestARangeTheServerMayIgnoreGetsTheWholeFile(t *testing.T) {
	s, _, _, inc := setup(t)
	putPartial(t, inc)
	for _, h := range []string{"bytes=0-0,2-3", "items=1-2", "bytes=5-3"} {
		resp, body := get(t, s, h)
		if resp.StatusCode != http.StatusOK || len(body) != int(track.Size) || resp.Header.Get("Content-Range") != "" {
			t.Errorf("%q: status %d, %d bytes, Content-Range %q", h, resp.StatusCode, len(body), resp.Header.Get("Content-Range"))
		}
	}
	resp, _ := get(t, s, "bytes=-0")
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes */%d", track.Size) {
		t.Errorf("unsatisfiable: %d %q", resp.StatusCode, resp.Header.Get("Content-Range"))
	}
}
