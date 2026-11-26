package serve

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// liveDaemon is the scripted slskd with a say over what Transfer reports per
// user, a delay on Download and a clock that jumps when Download is called.
type liveDaemon struct {
	*scripted
	tmu   sync.Mutex
	tr    map[string]slskd.Transfer
	delay time.Duration
	clk   *fakeClock
	jump  time.Duration
}

func (d *liveDaemon) Download(ctx context.Context, user, filename string, size int64) error {
	if d.delay > 0 {
		time.Sleep(d.delay)
	}
	if d.jump > 0 {
		d.clk.Advance(d.jump)
	}
	return d.scripted.Download(ctx, user, filename, size)
}

func (d *liveDaemon) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	d.tmu.Lock()
	tr, ok := d.tr[user]
	d.tmu.Unlock()
	if ok {
		tr.Filename = filename
		return tr, true, nil
	}
	return d.scripted.Transfer(ctx, user, filename)
}

func (d *liveDaemon) setTransfer(user string, tr slskd.Transfer) {
	d.tmu.Lock()
	defer d.tmu.Unlock()
	if d.tr == nil {
		d.tr = map[string]slskd.Transfer{}
	}
	d.tr[user] = tr
}

func liveServer(t *testing.T, errs ...error) (*Server, *liveDaemon, *fakeClock, string) {
	s, sd, clk, _, inc := scriptedServer(t, errs...)
	d := &liveDaemon{scripted: sd, clk: clk}
	s.Daemon = func() Daemon { return d }
	return s, d, clk, inc
}

// withSources gives the file n sources: peer, second, third.
func withSources(s *Server, n int) {
	names := []string{"second", "third"}
	s.Alternates = func(string, library.File) []Source {
		var out []Source
		for _, u := range names[:n-1] {
			out = append(out, Source{User: u, File: library.File{Path: track.Path, Remote: `share\` + u + `\03 Bitch ("Rough Mix").flac`, Size: track.Size}})
		}
		return out
	}
}

func failures(s *Server) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.plays {
		return p.failures
	}
	return 0
}

func putStale(t *testing.T, inc string, n int) {
	t.Helper()
	dir := filepath.Join(inc, "peer", "music", "Metallica")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content()[:n], 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSeveralSourcesAreEachAskedOncePerPassAndTheCoolDownDoubles(t *testing.T) {
	for _, n := range []int{2, 3} {
		s, d, clk, _ := liveServer(t, errors.New("slskd answered 500: failed to connect"))
		withSources(s, n)
		order := []string{"peer", "second", "third"}[:n]
		var want []string
		for cycle, cool := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute} {
			if err := s.Start(context.Background(), "peer", track); err == nil {
				t.Fatalf("%d sources, cycle %d: Start succeeded", n, cycle)
			}
			want = append(want, order...)
			if got := strings.Join(d.asked, ","); got != strings.Join(want, ",") {
				t.Fatalf("%d sources, cycle %d: asked %s, want %s", n, cycle, got, strings.Join(want, ","))
			}
			if got := cooldown(s, clk); got != cool {
				t.Fatalf("%d sources, cycle %d: cool-down %s, want %s", n, cycle, got, cool)
			}
			// While it cools nobody is asked, however often Ether repeats.
			clk.Advance(cool - time.Second)
			for i := 0; i < 5; i++ {
				_ = s.Start(context.Background(), "peer", track)
			}
			if len(d.asked) != len(want) {
				t.Fatalf("%d sources, cycle %d: asked during the cool-down: %v", n, cycle, d.asked)
			}
			clk.Advance(2 * time.Second)
		}
	}
}

func TestAfterTheCoolDownASourceWhoseMarkExpiredIsAskedBeforeTheOthers(t *testing.T) {
	s, d, clk, _ := liveServer(t, errors.New("failed to connect"))
	withSources(s, 3)
	_ = s.Start(context.Background(), "peer", track) // peer, second, third fail
	// Only "third" is forgiven; the cool-down is over too.
	s.mu.Lock()
	for _, p := range s.plays {
		p.bad["third"] = clk.Now().Add(-11 * time.Minute)
	}
	s.mu.Unlock()
	clk.Advance(2 * time.Minute)
	n := len(d.asked)
	_ = s.Start(context.Background(), "peer", track)
	if got := strings.Join(d.asked[n:], ","); got != "third,peer,second" {
		t.Errorf("asked %s", got)
	}
}

func TestTwentyRequestsForAFileWithTwoFailingSourcesAskEachSourceOncePerCycle(t *testing.T) {
	s, d, clk, _ := liveServer(t, errors.New("failed to connect"))
	d.delay = 2 * time.Millisecond
	withSources(s, 2)
	want := ""
	for cycle := 0; cycle < 3; cycle++ {
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); _ = s.Start(context.Background(), "peer", track) }()
		}
		wg.Wait()
		if want += "peer,second,"; strings.Join(d.asked, ",")+"," != want {
			t.Fatalf("cycle %d: asked %v", cycle, d.asked)
		}
		clk.Advance(cooldown(s, clk) + time.Second)
	}
}

func TestAStalePartialFileDoesNotResetTheFailureCount(t *testing.T) {
	s, d, clk, inc := liveServer(t)
	s.FirstByte, s.OpenLimit, s.Stall = 5*time.Second, 5*time.Second, 300*time.Millisecond
	putStale(t, inc, 1000)
	d.states = map[string]string{"peer": "Completed, Errored"}
	for i, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute} {
		_, _ = get(t, s, "")
		if got := cooldown(s, clk); got != want {
			t.Fatalf("round %d: cool-down %s, want %s", i, got, want)
		}
		clk.Advance(want + time.Second)
	}
}

func TestOldBytesAreServedButDoNotEndACoolDown(t *testing.T) {
	s, d, clk, inc := liveServer(t, errors.New("failed to connect"))
	_ = s.Start(context.Background(), "peer", track)
	putStale(t, inc, 1000)
	clk.Advance(2 * time.Minute)
	d.errs, d.states = nil, map[string]string{"peer": "Queued, Remotely"}
	s.Stall = 200 * time.Millisecond
	_, body := get(t, s, "bytes=0-99")
	if len(body) != 100 {
		t.Errorf("the resumed file's old bytes are served: %d", len(body))
	}
	if failures(s) != 1 {
		t.Errorf("failures %d after serving old bytes", failures(s))
	}
}

func TestBytesFromTheTransferInProgressDoCountAsSuccess(t *testing.T) {
	s, d, clk, inc := liveServer(t, errors.New("failed to connect"))
	s.FirstByte, s.OpenLimit, s.Stall = 5*time.Second, 5*time.Second, 2500*time.Millisecond
	_ = s.Start(context.Background(), "peer", track)
	clk.Advance(2 * time.Minute)
	_ = s.Start(context.Background(), "peer", track)
	clk.Advance(5 * time.Minute)
	if failures(s) != 2 {
		t.Fatalf("failures %d", failures(s))
	}
	putStale(t, inc, 1000)
	d.errs = nil
	d.setTransfer("peer", slskd.Transfer{State: "InProgress", BytesTransferred: 1000, Size: track.Size})
	// One look at a record proves nothing; the count rising between two does.
	go func() {
		time.Sleep(400 * time.Millisecond)
		d.setTransfer("peer", slskd.Transfer{State: "InProgress", BytesTransferred: 2000, Size: track.Size})
	}()
	_, _ = get(t, s, "") // serves the 1000 bytes, then stalls
	// The transfer was shown moving, so the count started over: this stall is the first failure.
	if got := cooldown(s, clk); got != time.Minute {
		t.Errorf("cool-down %s, want 1m0s", got)
	}
}

func TestAFlowingDownloadIsServedWhileItsEntryCools(t *testing.T) {
	s, d, _, inc := liveServer(t)
	s.FirstByte, s.OpenLimit, s.Stall = 5*time.Second, 5*time.Second, 300*time.Millisecond
	d.jump = 10 * time.Second // the first byte is late
	d.setTransfer("peer", slskd.Transfer{State: "Queued, Remotely"})
	if resp, _ := get(t, s, ""); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("first request: %d", resp.StatusCode)
	}
	d.jump = 0
	if _, ok := s.Cooling("peer", track); !ok {
		t.Fatal("not cooling after the first-byte miss")
	}
	// A partial is on disk but nothing moves: still refused, still no Download.
	putStale(t, inc, 1000)
	for _, st := range []string{"Queued, Remotely", "Completed, Errored", "InProgress"} {
		d.setTransfer("peer", slskd.Transfer{State: st})
		if resp, _ := get(t, s, ""); resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("%s: a partial that is not growing is refused, got %d", st, resp.StatusCode)
		}
		if err := s.Start(context.Background(), "peer", track); err == nil {
			t.Fatalf("%s: Start accepted", st)
		}
	}
	if d.count() != 1 {
		t.Fatalf("downloads %d", d.count())
	}
	// The queue releases: slskd reports bytes moving and writes the file.
	d.setTransfer("peer", slskd.Transfer{State: "InProgress", BytesTransferred: 5000, Size: track.Size})
	putStale(t, inc, int(track.Size))
	resp, body := get(t, s, "")
	if resp.StatusCode != http.StatusOK || len(body) != int(track.Size) {
		t.Fatalf("flowing file: status %d, %d bytes", resp.StatusCode, len(body))
	}
	if d.count() != 1 {
		t.Errorf("slskd must not be asked again: %d downloads", d.count())
	}
	if _, ok := s.Cooling("peer", track); ok {
		t.Error("still cooling")
	}
}

func TestACoolingFileWithAStuckTransferStaysRefused(t *testing.T) {
	s, d, _, _ := liveServer(t, errors.New("failed to connect"))
	_ = s.Start(context.Background(), "peer", track)
	// slskd keeps saying InProgress with the same count: nothing moves.
	d.setTransfer("peer", slskd.Transfer{State: "InProgress", BytesTransferred: 5000})
	s.note("peer", track, "peer", 5000)
	for i := 0; i < 3; i++ {
		if err := s.Start(context.Background(), "peer", track); err == nil {
			t.Fatal("Start accepted a stuck transfer")
		}
	}
	if _, ok := s.Cooling("peer", track); !ok {
		t.Error("not cooling")
	}
	// Then it moves.
	d.setTransfer("peer", slskd.Transfer{State: "InProgress", BytesTransferred: 9000})
	if _, ok := s.Cooling("peer", track); ok {
		t.Error("a moving transfer ends the cool-down")
	}
	if d.count() != 1 {
		t.Errorf("downloads %d", d.count())
	}
}

func TestARequestCancelledDuringTheRescueSearchStartsNoCoolDownAndBlamesNobody(t *testing.T) {
	s, d, _, _ := liveServer(t, errors.New("failed to connect"))
	withSources(s, 2)
	s.Rescue = func(ctx context.Context, f library.File) ([]Source, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	err := s.Start(ctx, "peer", track)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err %v", err)
	}
	if _, ok := s.Cooling("peer", track); ok {
		t.Error("cooling")
	}
	// peer really failed before the search; second's failure was cut short by
	// the cancel: it is not marked bad, but it was asked, so it stays tried.
	if failures(s) != 0 || badUsers(s) != 1 {
		t.Errorf("failures %d, bad users %d", failures(s), badUsers(s))
	}
	s.mu.Lock()
	for _, p := range s.plays {
		if _, bad := p.bad["second"]; bad {
			t.Error("the user whose failure was cut short by the cancel is marked bad")
		}
		if !p.tried["second"] {
			t.Error("a user who was asked in this pass must stay tried")
		}
	}
	s.mu.Unlock()
	if n := d.count(); n != 2 {
		t.Errorf("downloads %d", n)
	}
	// The next requests ask nobody again: the pass ends and the file cools.
	s.Rescue = nil
	for i := 0; i < 3; i++ {
		_ = s.Start(context.Background(), "peer", track)
	}
	if n := d.count(); n != 2 {
		t.Errorf("a user was asked twice in one pass: %d downloads", n)
	}
	if _, ok := s.Cooling("peer", track); !ok {
		t.Error("not cooling after the pass ended")
	}
}

func TestRangeUnitsAreCaseInsensitiveAndHugeNumbersAreClampedOrRefused(t *testing.T) {
	cases := []struct {
		h          string
		size       int64
		start, end int64
		kind       rangeKind
	}{
		{"BYTES=0-9", 100, 0, 9, rangePartial},
		{"Bytes=-3", 100, 97, 99, rangePartial},
		{" bYtEs=5-", 100, 5, 99, rangePartial},
		{"bytes=0-99999999999999999999", 10, 0, 9, rangePartial},
		{"bytes=0-9223372036854775807", 10, 0, 9, rangePartial},
		{"bytes=3-99999999999999999999", 10, 3, 9, rangePartial},
		{"bytes=-99999999999999999999", 10, 0, 9, rangePartial},
		{"bytes=-99999999999999999999", 0, 0, 0, rangeRefused},
		{"bytes=9223372036854775808-", 10, 0, 0, rangeRefused},
		{"bytes=99999999999999999999-99999999999999999999", 10, 0, 0, rangeRefused},
		{"bytes=10-", 10, 0, 0, rangeRefused},
		{"bytes=0x1-2", 10, 0, 0, rangeIgnore},
		{"bytes=-1-2", 10, 0, 0, rangeIgnore},
		{"bits=0-9", 10, 0, 0, rangeIgnore},
	}
	for _, c := range cases {
		st, en, kind := rangeFor(c.h, c.size)
		if kind != c.kind || (kind == rangePartial && (st != c.start || en != c.end)) {
			t.Errorf("%q size %d: got %d-%d kind %d, want %d-%d kind %d", c.h, c.size, st, en, kind, c.start, c.end, c.kind)
		}
		if kind == rangePartial && !(0 <= st && st <= en && en < c.size) {
			t.Errorf("%q size %d: %d-%d out of bounds", c.h, c.size, st, en)
		}
	}
}

func TestAnUpperCaseRangeUnitGetsAPartialAnswer(t *testing.T) {
	s, _, _, inc := setup(t)
	putPartial(t, inc)
	resp, body := get(t, s, "BYTES=0-9")
	if resp.StatusCode != http.StatusPartialContent || len(body) != 10 {
		t.Errorf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	resp, _ = get(t, s, "bytes=9223372036854775808-")
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("overflowing start: %d", resp.StatusCode)
	}
}
