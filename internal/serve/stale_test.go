package serve

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func staleSetup(t *testing.T) (*Server, *fakeClock) {
	s, d, _, inc := setup(t)
	d.silent = map[string]bool{"peer": true}
	clk := newClock()
	s.now = clk.Now
	s.FirstByte, s.Stall = 300*time.Millisecond, 600*time.Millisecond
	dir := filepath.Join(inc, "peer", "Metallica")
	_ = os.MkdirAll(dir, 0o755)
	// A partial left by an earlier attempt: bytes that are not this attempt's.
	if err := os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), make([]byte, 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	return s, clk
}

func pressOnce(s *Server) *httptest.ResponseRecorder {
	// A read-ahead beyond the stale bytes, as Ether's player makes it.
	r := httptest.NewRequest(http.MethodGet, "/play/id/0", nil)
	r.Header.Set("Range", "bytes=5000-")
	w := httptest.NewRecorder()
	s.Play(w, r, "peer", track)
	return w
}

func failuresOf(s *Server) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state("peer", track).failures
}

// A stale partial from an earlier attempt must not count as this attempt's
// bytes: failures keep counting across cool-downs (60 s, then 2 min).
func TestStaleBytesDoNotResetFailures(t *testing.T) {
	s, clk := staleSetup(t)
	for i, want := range []int{1, 2} {
		w := pressOnce(s)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("press %d: status %d, want 502", i+1, w.Code)
		}
		if got := failuresOf(s); got != want {
			t.Fatalf("press %d: failures %d, want %d (a stale partial reset them)", i+1, got, want)
		}
		clk.Advance(11 * time.Minute) // the cool-down and the dead mark have both expired
	}
}

// Nothing is written to the listener for a stale partial: the press does not
// look like a playing session.
func TestNoPlayingSessionFromStalePartial(t *testing.T) {
	s, clk := staleSetup(t)
	pressOnce(s)
	clk.Advance(2 * time.Minute)
	w := pressOnce(s)
	if w.Code != http.StatusBadGateway || w.Body.Len() > 100 {
		t.Errorf("status %d, %d body bytes: a stale partial was served as playing", w.Code, w.Body.Len())
	}
	if !s.Dead("peer", track) {
		t.Error("the silent peer should be dead for the file again")
	}
}

// R6, false playing, reproduced and recorded, not fixed. From byte 0 the stale
// prefix is served (200 and its bytes: a resume is legitimate), and with a
// partial on disk the first-byte rule and the early alternate (both need
// p == "") never fire, so a silent peer is given up only after Stall (90 s by
// default), far beyond Ether's 30 s. Judging "nothing arrived" by growth past
// base was tried and backs out: it changes TestZLSizeUserSwitch's expectation
// (two cool-downs instead of one). Flip the two assertions when it is fixed.
func TestStalePartialFromByteZeroIsGivenUpOnlyAfterStall(t *testing.T) {
	s, _ := staleSetup(t)
	r := httptest.NewRequest(http.MethodGet, "/play/id/0", nil)
	w := httptest.NewRecorder()
	start := time.Now()
	s.Play(w, r, "peer", track)
	took := time.Since(start)
	t.Logf("status %d, %d body bytes, took %s (Stall %s, FirstByte %s), failures %d", w.Code, w.Body.Len(), took, s.Stall, s.FirstByte, failuresOf(s))
	if w.Body.Len() != 1000 {
		t.Errorf("the stale prefix is served as it is: %d bytes", w.Body.Len())
	}
	if took < s.Stall-100*time.Millisecond {
		t.Errorf("given up after %s, before Stall %s: the known gap is closed, update this test", took, s.Stall)
	}
	if !s.Dead("peer", track) || failuresOf(s) != 1 {
		t.Errorf("dead=%v failures=%d", s.Dead("peer", track), failuresOf(s))
	}
}
