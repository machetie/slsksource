package serve

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// slowDaemon takes a while to answer a download request; until it has, the
// record slskd holds is the previous attempt's.
type slowDaemon struct {
	mu        sync.Mutex
	downloads int
	answered  bool
	take      time.Duration
	before    slskd.Transfer // the record until the request is answered
	after     slskd.Transfer // and afterwards
	block     bool           // Download never answers: it ends with its context
	blockLook bool           // Transfer never answers either
}

func (d *slowDaemon) Download(ctx context.Context, user, filename string, size int64) error {
	d.mu.Lock()
	d.downloads++
	d.mu.Unlock()
	if d.block {
		<-ctx.Done()
		return ctx.Err()
	}
	time.Sleep(d.take)
	d.mu.Lock()
	d.answered = true
	d.mu.Unlock()
	return nil
}

func (d *slowDaemon) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	if d.blockLook {
		<-ctx.Done()
		return slskd.Transfer{}, false, ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	tr := d.before
	if d.answered {
		tr = d.after
	}
	tr.Filename = filename
	return tr, tr.State != "", nil
}

func (d *slowDaemon) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.downloads
}

func slowServer(t *testing.T, d *slowDaemon) (*Server, *fakeClock, string) {
	s, _, _, inc := setup(t)
	clk := newClock()
	s.now = clk.Now
	s.Daemon = func() Daemon { return d }
	return s, clk, inc
}

func TestARecordFromAnEarlierAttemptDoesNotFailTheOneBeingAsked(t *testing.T) {
	d := &slowDaemon{take: 300 * time.Millisecond, before: slskd.Transfer{State: "Completed, Rejected"}, after: slskd.Transfer{State: "Queued, Remotely"}}
	s, clk, _ := slowServer(t, d)
	s.OpenLimit = 700 * time.Millisecond
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ { // the second request arrives while slskd is still being asked
		wg.Add(1)
		go func() { defer wg.Done(); get(t, s, "") }()
		time.Sleep(100 * time.Millisecond)
	}
	if _, cooling := s.Cooling("peer", track); cooling {
		t.Error("the file cools on the strength of an old record while its download is being asked for")
	}
	wg.Wait()
	if n := d.count(); n != 1 {
		t.Errorf("downloads %d", n)
	}
	// The attempt itself then failed once, for its own reason: not "Rejected".
	if got := cooldown(s, clk); got != time.Minute || failures(s) != 1 {
		t.Errorf("cool-down %s after %d failures, want 1m0s after 1", got, failures(s))
	}
}

func TestASourceThatLeavesAnEmptyFileAndSendsNothingIsAskedOnce(t *testing.T) {
	d := &slowDaemon{after: slskd.Transfer{State: "InProgress"}}
	s, clk, inc := slowServer(t, d)
	s.OpenLimit = 150 * time.Millisecond
	putStale(t, inc, 0) // slskd made the file, and no byte ever came
	// Time passes while a request waits: a source asked long ago, not just now.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				clk.Advance(time.Second)
			}
		}
	}()
	for i := 0; i < 4; i++ {
		if resp, _ := get(t, s, ""); resp.StatusCode != 502 {
			t.Fatalf("request %d: status %d", i, resp.StatusCode)
		}
	}
	if n := d.count(); n != 1 {
		t.Errorf("the silent user was asked %d times", n)
	}
	if _, cooling := s.Cooling("peer", track); !cooling {
		t.Error("not cooling")
	}
}

func TestARangeBeyondAStalePartialDoesNotAskTheUserAgainAndAgain(t *testing.T) {
	d := &slowDaemon{after: slskd.Transfer{State: "Queued, Remotely"}}
	s, _, inc := slowServer(t, d)
	s.OpenLimit = 150 * time.Millisecond
	putStale(t, inc, 1000)
	for i := 0; i < 3; i++ {
		get(t, s, "bytes=200000-")
	}
	if n := d.count(); n != 1 {
		t.Errorf("downloads %d", n)
	}
}

func TestAStuckInProgressRecordDoesNotResetTheCoolDown(t *testing.T) {
	for _, stuck := range []slskd.Transfer{
		{State: "InProgress", BytesTransferred: 5000},
		{State: "Completed, Succeeded", BytesTransferred: 300_000}, // and no file on disk
	} {
		d := &slowDaemon{after: stuck}
		s, clk, _ := slowServer(t, d)
		for i, want := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute} {
			if err := s.Start(context.Background(), "peer", track); err != nil {
				t.Fatalf("%s round %d: %v", stuck.State, i, err)
			}
			clk.Advance(10 * time.Second) // past the first-byte wait
			get(t, s, "")
			if got := cooldown(s, clk); got != want {
				t.Fatalf("%s round %d: cool-down %s, want %s", stuck.State, i, got, want)
			}
			clk.Advance(11 * time.Minute)
		}
		if n := d.count(); n != 5 {
			t.Errorf("%s: downloads %d", stuck.State, n)
		}
	}
}

func TestLookingForALiveTransferIsBoundedAndShared(t *testing.T) {
	d := &slowDaemon{blockLook: true}
	s, clk, _ := slowServer(t, d)
	s.Alternates = func(string, library.File) []Source {
		return []Source{{User: "second", File: track}, {User: "third", File: track}, {User: "fourth", File: track}}
	}
	s.mu.Lock()
	p := s.state("peer", track)
	p.coolUntil, p.coolReason = clk.Now().Add(10*time.Minute), "x"
	for _, src := range p.sources {
		s.markDead(src) // a cool-down is what follows every source failing
	}
	s.mu.Unlock()
	t0 := time.Now()
	if _, cooling := s.Cooling("peer", track); !cooling {
		t.Fatal("not cooling")
	}
	if took := time.Since(t0); took > reviveWithin+time.Second {
		t.Errorf("four sources and a slskd that does not answer: %s", took)
	}
	// Whoever asks next does not look again at once.
	t0 = time.Now()
	for i := 0; i < 5; i++ {
		s.Cooling("peer", track)
		_ = s.Start(context.Background(), "peer", track)
	}
	if took := time.Since(t0); took > 200*time.Millisecond {
		t.Errorf("repeat requests waited on slskd again: %s", took)
	}
}

func TestADownloadRequestCutShortIsNotSentASecondTime(t *testing.T) {
	d := &slowDaemon{block: true}
	s, _, _ := slowServer(t, d)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := s.Start(ctx, "peer", track); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
	// slskd may have taken the request: the attempt stands.
	for i := 0; i < 3; i++ {
		if err := s.Start(context.Background(), "peer", track); err != nil {
			t.Fatalf("a later request: %v", err)
		}
	}
	if n := d.count(); n != 1 {
		t.Errorf("the user was asked %d times", n)
	}
	if badUsers(s) != 0 || failures(s) != 0 {
		t.Error("a listener leaving blamed the user")
	}
	// A request already cancelled asks nobody.
	d2 := &slowDaemon{}
	s2, _, _ := slowServer(t, d2)
	done, stop := context.WithCancel(context.Background())
	stop()
	if err := s2.Start(done, "peer", track); !errors.Is(err, context.Canceled) || d2.count() != 0 {
		t.Errorf("err %v, downloads %d", err, d2.count())
	}
}
