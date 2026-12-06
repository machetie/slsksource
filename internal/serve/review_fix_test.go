package serve

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
)

// budgetGet is get with the budget the fallback layer puts on a press.
func budgetGet(t *testing.T, s *Server, rng string, budget time.Duration) (*http.Response, []byte) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Play(w, r.WithContext(WithBudget(r.Context(), budget)), "peer", track)
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

// A stream that has played for longer than the budget, whose source then fails
// mid-file, continues from the untried alternate: the budget bounds the first
// bytes only.
func TestStreamPastTheBudgetStillMovesToTheAlternateMidFile(t *testing.T) {
	s, d, down, inc := setup(t)
	all := content()
	s.Stall, s.FirstByte = 20*time.Second, 900*time.Millisecond
	second := library.File{Path: track.Path, Remote: `share\Metallica - Load\03 Bitch ("Rough Mix").flac`, Size: track.Size}
	s.Alternates = func(user string, f library.File) []Source { return []Source{{User: "second", File: second}} }
	d.onUser = func(user string) {
		if user == "peer" {
			dir := filepath.Join(inc, "peer", "music", "Metallica")
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), all[:120_000], 0o644)
			time.Sleep(500 * time.Millisecond) // the stream has outlived its 400 ms budget
			d.mu.Lock()
			d.states = map[string]string{"peer": "Completed, Errored"}
			d.mu.Unlock()
			return
		}
		dir := filepath.Join(inc, "second", "share", "Metallica - Load")
		_ = os.MkdirAll(dir, 0o755)
		p := filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`)
		_ = os.WriteFile(p, all, 0o644)
		time.Sleep(30 * time.Millisecond)
		final := filepath.Join(down, "Metallica - Load")
		_ = os.MkdirAll(final, 0o755)
		_ = os.Rename(p, filepath.Join(final, `03 Bitch (_Rough Mix_).flac`))
	}
	start := time.Now()
	resp, body := budgetGet(t, s, "", 400*time.Millisecond)
	if took := time.Since(start); took < 500*time.Millisecond {
		t.Fatalf("the test needs a stream longer than the budget, took %s", took)
	}
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, all) {
		t.Fatalf("status %d, %d of %d bytes: the stream was cut after the budget", resp.StatusCode, len(body), len(all))
	}
	d.mu.Lock()
	asked := append([]string{}, d.asked...)
	d.mu.Unlock()
	if len(asked) != 2 || asked[1] != "second" {
		t.Errorf("asked %v, want peer then second", asked)
	}
}

// A read from the middle of the file keeps the old wait (OpenLimit), not the
// press's budget.
func TestMidFileRangeKeepsTheOpenLimit(t *testing.T) {
	s, d, _, _ := setup(t)
	d.silent = map[string]bool{"peer": true}
	s.OpenLimit, s.FirstByte, s.Stall = 900*time.Millisecond, 5*time.Second, 20*time.Second
	start := time.Now()
	resp, _ := budgetGet(t, s, "bytes=5000-", 300*time.Millisecond)
	took := time.Since(start)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if took < 800*time.Millisecond {
		t.Errorf("gave up after %s: the budget cut a mid-file wait short (OpenLimit 900ms)", took)
	}
}

func TestWithoutBudgetEndsTheBudget(t *testing.T) {
	ctx := WithBudget(context.Background(), time.Hour)
	if _, ok := BudgetLeft(ctx); !ok {
		t.Fatal("budget expected")
	}
	if _, ok := BudgetLeft(WithoutBudget(ctx)); ok {
		t.Error("WithoutBudget must end it")
	}
}

// (a) a dead mark goes when that peer's file arrives, also when it arrives
// whole at once and is served from the finished file.
func TestDeadMarkClearedWhenTheFileArrivesFast(t *testing.T) {
	all := content()
	finish := func(down string) {
		dir := filepath.Join(down, "Metallica")
		_ = os.MkdirAll(dir, 0o755)
		// Write beside the final name and rename, so the server never sees a half-written file.
		tmp := filepath.Join(down, ".finish.tmp")
		_ = os.WriteFile(tmp, all, 0o644)
		_ = os.Rename(tmp, filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`))
	}
	t.Run("already finished", func(t *testing.T) {
		s, _, down, _ := setup(t)
		s.mu.Lock()
		s.markDead(s.state("peer", track).sources[0])
		s.mu.Unlock()
		finish(down)
		if resp, body := get(t, s, ""); resp.StatusCode != 200 || !bytes.Equal(body, all) {
			t.Fatalf("status %d", resp.StatusCode)
		}
		if s.Dead("peer", track) {
			t.Error("the mark stayed after the file was served whole")
		}
	})
	t.Run("arrives while asked", func(t *testing.T) {
		s, d, down, _ := setup(t)
		s.mu.Lock()
		s.markDead(s.state("peer", track).sources[0])
		s.mu.Unlock()
		d.onStart = func() { finish(down) }
		if resp, body := get(t, s, ""); resp.StatusCode != 200 || !bytes.Equal(body, all) {
			t.Fatalf("status %d", resp.StatusCode)
		}
		if s.Dead("peer", track) {
			t.Error("the mark stayed after the file arrived")
		}
	})
}

// (b) a primary that lost the race to a parallel alternate is not dead.
func TestLostRaceIsNotMarkedDead(t *testing.T) {
	s, _ := parSetup(t)
	s.AltParallel, s.AltStartAfter, s.FirstByte = 2, 150*time.Millisecond, 2*time.Second
	resp, body := get(t, s, "")
	if resp.StatusCode != 200 || !bytes.Equal(body, content()) {
		t.Fatalf("status %d, %d bytes", resp.StatusCode, len(body))
	}
	if s.Dead("peer", track) {
		t.Error("the silent peer only lost a race to an alternate: it is not dead")
	}
}

// (b) a failure noted after the listener left marks nobody.
func TestListenerLeavingMarksNobodyDead(t *testing.T) {
	s, _, _, _ := setup(t)
	s.mu.Lock()
	src := s.state("peer", track).sources[0]
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.next(ctx, "peer", track, src, "nothing arrived in 9s")
	if s.Dead("peer", track) {
		t.Error("a request cut by the listener's disconnect must not mark the source dead")
	}
	// A real silence does.
	s.mu.Lock()
	p := s.state("peer", track)
	p.failed, p.tried = "", nil
	s.mu.Unlock()
	s.next(context.Background(), "peer", track, src, "nothing arrived in 9s")
	if !s.Dead("peer", track) {
		t.Error("no data in the first-byte wait marks the source dead")
	}
}

// (c) a pass that failed on slskd's own refusal is "soft": not gone.
func TestCoolingSoftOnlyForSlskdRefusals(t *testing.T) {
	s, _, _, _, _ := scriptedServer(t, refused)
	if err := s.Start(context.Background(), "peer", track); err == nil {
		t.Fatal("should fail")
	}
	if !s.CoolingSoft("peer", track) {
		t.Error("an HTTP 500 from slskd is transient: soft")
	}
	s2, d2, _, _ := setup(t)
	d2.state = "Completed, Errored"
	if resp, _ := get(t, s2, ""); resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if s2.CoolingSoft("peer", track) {
		t.Error("slskd ending the transfer with an error is the peer failing: not soft")
	}
}

// (d) with the budget spent a copy is not started with a sliver of time.
func TestAttemptWithTheBudgetSpentIsSkipped(t *testing.T) {
	s, d, _, _ := setup(t)
	s.FirstByte = 150 * time.Millisecond
	r := httptest.NewRequest(http.MethodGet, "/play/id/0", nil)
	r = r.WithContext(WithBudget(r.Context(), time.Millisecond))
	time.Sleep(5 * time.Millisecond)
	w := httptest.NewRecorder()
	answered, err := s.Attempt(w, r, "peer", track)
	if answered || err == nil {
		t.Fatalf("answered=%v err=%v: want the attempt skipped", answered, err)
	}
	if d.downloads != 0 {
		t.Errorf("downloads %d: nothing is asked with no time left", d.downloads)
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}
