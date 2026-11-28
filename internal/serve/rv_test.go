package serve

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

type downDaemon struct {
	*fakeDaemon
	err error
}

func (d downDaemon) Download(ctx context.Context, user, filename string, size int64) error {
	return d.err
}

func TestRVAttemptFalseWhenSlskdDown(t *testing.T) {
	for _, e := range []error{slskd.ErrNotConnected, slskd.ErrUnreachable, slskd.ErrBusy} {
		s, d, _, _ := setup(t)
		s.OpenLimit = 400 * time.Millisecond
		s.BusyWait = 20 * time.Millisecond
		s.Daemon = func() Daemon { return downDaemon{d, e} }
		w := httptest.NewRecorder()
		ans, err := s.Attempt(w, httptest.NewRequest("GET", "/x", nil), "peer", track)
		t.Logf("%v: answered=%v err=%v is=%v", e, ans, err, errors.Is(err, e))
		_, cool := s.Cooling("peer", track)
		t.Logf("   cooling after: %v", cool)
	}
}

func TestRVSameUserAskedTwice(t *testing.T) {
	s, d, _, _ := setup(t)
	s.OpenLimit = 400 * time.Millisecond
	d.refuse = map[string]bool{"alice": true, "bob": true}
	s.Alternates = func(user string, f library.File) []Source {
		if user == "alice" {
			return []Source{{User: "bob", File: f}}
		}
		return nil
	}
	w := httptest.NewRecorder()
	ans, err := s.Attempt(w, httptest.NewRequest("GET", "/x", nil), "alice", track)
	t.Logf("A: %v %v asked=%v", ans, err, d.asked)
	// fallback now picks bob (same remote file) as the substitute
	ans, err = s.Attempt(w, httptest.NewRequest("GET", "/x", nil), "bob", track)
	t.Logf("B: %v %v asked=%v", ans, err, d.asked)
}

func TestRVStalePartialStillAnswers(t *testing.T) {
	s, d, _, inc := setup(t)
	s.OpenLimit = 800 * time.Millisecond
	s.Stall = 300 * time.Millisecond
	dir := filepath.Join(inc, "peer", "music", "Metallica")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, `03 Bitch (_Rough Mix_).flac`), content()[:100_000], 0o644)
	d.state = "Completed, Errored" // the uploader is gone
	w := httptest.NewRecorder()
	ans, err := s.Attempt(w, httptest.NewRequest("GET", "/x", nil), "peer", track)
	t.Logf("answered=%v err=%v body=%d status=%d", ans, err, w.Body.Len(), w.Code)
	w = httptest.NewRecorder()
	ans, err = s.Attempt(w, httptest.NewRequest("GET", "/x", nil), "peer", track)
	t.Logf("2nd: answered=%v err=%v body=%d status=%d", ans, err, w.Body.Len(), w.Code)
}
