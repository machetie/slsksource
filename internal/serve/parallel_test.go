package serve

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// parDaemon is a slskd where "peer" accepts the request and never sends, and
// "alt" delivers the whole file at once. It records who was asked when, and
// who was cancelled.
type parDaemon struct {
	mu        sync.Mutex
	inc       string
	began     time.Time
	asked     map[string]time.Duration
	cancelled []string
}

func (d *parDaemon) Download(ctx context.Context, user, filename string, size int64) error {
	d.mu.Lock()
	if d.asked == nil {
		d.asked = map[string]time.Duration{}
	}
	d.asked[user] = time.Since(d.began)
	d.mu.Unlock()
	if user == "alt" {
		dir := filepath.Join(d.inc, "alt", "music", "Metallica")
		_ = os.MkdirAll(dir, 0o755)
		return os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content(), 0o644)
	}
	return nil
}

func (d *parDaemon) Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error) {
	return slskd.Transfer{Filename: filename, State: "InProgress"}, true, nil
}

func (d *parDaemon) Cancel(ctx context.Context, user, filename string) error {
	d.mu.Lock()
	d.cancelled = append(d.cancelled, user)
	d.mu.Unlock()
	return nil
}

func (d *parDaemon) cancels() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.cancelled...)
}

func parSetup(t *testing.T) (*Server, *parDaemon) {
	s, _, _, inc := setup(t)
	d := &parDaemon{inc: inc, began: time.Now()}
	s.Daemon = func() Daemon { return d }
	s.Stall = 20 * time.Second
	s.Alternates = func(user string, f library.File) []Source {
		return []Source{{User: "alt", File: f}}
	}
	return s, d
}

// With the defaults a peer that sends nothing costs 3 s, not the 9 s
// first-byte wait: the alternate is asked beside it, wins, and the silent
// peer's transfer is cancelled.
func TestSilentPeerDoesNotHoldBackTheAlternateAtTheDefaults(t *testing.T) {
	s, d := parSetup(t)
	s.AltParallel = 2 // what main sets by default; AltStartAfter and FirstByte are left at theirs
	start := time.Now()
	resp, body := get(t, s, "")
	took := time.Since(start)
	if resp.StatusCode != 200 || !bytes.Equal(body, content()) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	if took > 4500*time.Millisecond {
		t.Errorf("the file took %s, want about 3 s", took)
	}
	if at := d.asked["alt"]; at < 2900*time.Millisecond || at > 4*time.Second {
		t.Errorf("alternate asked at %s, want about 3 s", at)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(d.cancels()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := d.cancels(); len(got) != 1 || got[0] != "peer" {
		t.Errorf("cancelled %v, want [peer]", got)
	}
	if n := len(d.asked); n != 2 {
		t.Errorf("%d users asked, want 2 (nobody twice)", n)
	}
}

// AltParallel=1 is the old behaviour: the alternate waits for the first-byte
// wait to pass, and nothing is cancelled.
func TestOneAtATimeAsksTheAlternateOnlyAfterFirstByte(t *testing.T) {
	s, d := parSetup(t)
	s.AltParallel, s.AltStartAfter, s.FirstByte = 1, 100*time.Millisecond, 700*time.Millisecond
	resp, body := get(t, s, "")
	if resp.StatusCode != 200 || !bytes.Equal(body, content()) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	if at := d.asked["alt"]; at < 700*time.Millisecond {
		t.Errorf("alternate asked at %s, before the first-byte wait", at)
	}
	time.Sleep(100 * time.Millisecond)
	if got := d.cancels(); len(got) != 0 {
		t.Errorf("cancelled %v, want none", got)
	}
}

// A delay at or above the first-byte wait starts nothing in parallel.
func TestAltStartAfterBeyondFirstByteStartsNothingEarly(t *testing.T) {
	s, d := parSetup(t)
	s.AltParallel, s.AltStartAfter, s.FirstByte = 2, time.Second, 600*time.Millisecond
	get(t, s, "")
	if at := d.asked["alt"]; at < 600*time.Millisecond {
		t.Errorf("alternate asked at %s, before the first-byte wait", at)
	}
}

// The primary delivers first: the alternate asked beside it is cancelled.
func TestPrimaryDeliveringCancelsTheAlternateAskedBesideIt(t *testing.T) {
	s, d := parSetup(t)
	s.AltParallel, s.AltStartAfter, s.FirstByte = 2, 100*time.Millisecond, 2*time.Second
	s.Alternates = func(user string, f library.File) []Source { return []Source{{User: "slow", File: f}} }
	inner := d
	s.Daemon = func() Daemon { return inner }
	go func() { // peer's bytes land 400 ms in
		time.Sleep(400 * time.Millisecond)
		dir := filepath.Join(d.inc, "peer", "music", "Metallica")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content(), 0o644)
	}()
	resp, body := get(t, s, "")
	if resp.StatusCode != 200 || !bytes.Equal(body, content()) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(d.cancels()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := d.cancels(); len(got) != 1 || got[0] != "slow" {
		t.Errorf("cancelled %v, want [slow]", got)
	}
}
