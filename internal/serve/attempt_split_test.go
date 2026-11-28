package serve

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAttemptWritesNothingWhenNothingCanBeSent(t *testing.T) {
	s, d, _, _ := setup(t)
	d.state = "Completed, Errored"
	r := httptest.NewRequest("GET", "/play/x/0", nil)
	w := httptest.NewRecorder()
	answered, err := s.Attempt(w, r, "peer", track)
	if answered || err == nil {
		t.Fatalf("answered=%v err=%v", answered, err)
	}
	if w.Body.Len() != 0 || w.Flushed {
		t.Errorf("Attempt wrote %q", w.Body.String())
	}
	for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := w.Header().Get(h); v != "" {
			t.Errorf("%s left behind: %q", h, v)
		}
	}
}

func TestPlayStillWrites502WithTheErrorText(t *testing.T) {
	s, d, _, _ := setup(t)
	d.state = "Completed, Errored"
	r := httptest.NewRequest("GET", "/play/x/0", nil)
	w := httptest.NewRecorder()
	s.Play(w, r, "peer", track)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status %d", w.Code)
	}
	if b := w.Body.String(); !strings.Contains(b, "the file did not arrive") && !strings.Contains(b, "could not be started") {
		t.Errorf("body %q", b)
	}
}
