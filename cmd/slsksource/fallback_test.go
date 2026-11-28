package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
)

type fakePlayer struct {
	mu       sync.Mutex
	works    map[string]bool // user -> Attempt answers
	arrived  map[string]bool
	cooling  map[string]string
	attempts []string
	delay    time.Duration
}

func (p *fakePlayer) Attempt(w http.ResponseWriter, r *http.Request, user string, f library.File) (bool, error) {
	p.mu.Lock()
	p.attempts = append(p.attempts, user)
	ok := p.works[user]
	d := p.delay
	p.mu.Unlock()
	if d > 0 {
		time.Sleep(d)
	}
	if !ok {
		return false, errors.New("the download could not be started: " + user)
	}
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "bytes from "+user+" "+f.Remote)
	return true, nil
}

func (p *fakePlayer) Arrived(user string, f library.File) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.arrived[user]
}

func (p *fakePlayer) Cooling(user string, f library.File) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.cooling[user]
	return r, ok
}

func (p *fakePlayer) tried() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.attempts, ",")
}

type finder struct {
	mu     sync.Mutex
	calls  int
	skips  []map[string]bool
	copies []library.Copy
	err    error
	delay  time.Duration
}

func (fd *finder) find(ctx context.Context, f library.File, skip func(string) bool) ([]library.Copy, error) {
	fd.mu.Lock()
	fd.calls++
	copies, err, d := fd.copies, fd.err, fd.delay
	fd.mu.Unlock()
	if d > 0 {
		time.Sleep(d)
	}
	var out []library.Copy
	for _, c := range copies {
		if skip == nil || !skip(c.User) {
			out = append(out, c)
		}
	}
	return out, err
}

func (fd *finder) n() int { fd.mu.Lock(); defer fd.mu.Unlock(); return fd.calls }

func copyOf(user string) library.Copy {
	return library.Copy{User: user, File: library.File{Path: "Song.mp3", Remote: `x\` + user + `.mp3`, Size: 10}}
}

var orig = library.File{Path: "Song.flac", Remote: `x\Song.flac`, Size: 100}

func newFB(p *fakePlayer, fd *finder) *fallback {
	return &fallback{player: p, find: fd.find}
}

func get(fb *fallback, hdr, ctxCancel string) *httptest.ResponseRecorder {
	return do(fb, hdr, ctxCancel == "cancel")
}

func do(fb *fallback, rng string, cancelled bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "/play/id/0", nil)
	if rng != "" {
		r.Header.Set("Range", rng)
	}
	if cancelled {
		c, cancel := context.WithCancel(r.Context())
		cancel()
		r = r.WithContext(c)
	}
	w := httptest.NewRecorder()
	fb.Play(w, r, "alice", orig)
	return w
}

func TestFallbackFirstCopyAnswersWithoutSearch(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"alice": true}}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	w := do(newFB(p, fd), "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "alice") {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	if fd.n() != 0 || p.tried() != "alice" {
		t.Errorf("find=%d tried=%s", fd.n(), p.tried())
	}
}

func TestFallbackSecondCopyAnswersTheSameRequestAndIsSticky(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := newFB(p, fd)
	w := do(fb, "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "bob") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if p.tried() != "alice,bob" || fd.n() != 1 {
		t.Errorf("tried=%s find=%d", p.tried(), fd.n())
	}
	w = do(fb, "bytes=0-", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "bob") {
		t.Fatalf("second: %d %q", w.Code, w.Body.String())
	}
	if p.tried() != "alice,bob,bob" || fd.n() != 1 {
		t.Errorf("sticky: tried=%s find=%d", p.tried(), fd.n())
	}
	u, f := fb.current("alice", orig)
	if u != "bob" || f.Remote != `x\bob.mp3` {
		t.Errorf("current: %s %+v", u, f)
	}
}

func TestFallbackSkipsTheUserThatFailedAndPassesTriedUsers(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"carol": true}}
	// find returns the failed original user too; fallback must skip it
	fd := &finder{copies: []library.Copy{copyOf("alice"), copyOf("carol")}}
	w := do(newFB(p, fd), "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "carol") {
		t.Errorf("%d %q tried=%s", w.Code, w.Body.String(), p.tried())
	}
}

func TestFallbackNoSubstitutionWhenRangeNotFromStart(t *testing.T) {
	p := &fakePlayer{}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	w := do(newFB(p, fd), "bytes=100-", false)
	if w.Code != 502 || fd.n() != 0 || p.tried() != "alice" {
		t.Errorf("%d find=%d tried=%s", w.Code, fd.n(), p.tried())
	}
}

// An uploader that sent part of the file and died: a request from the first
// byte is answered with another copy, whole.
func TestFallbackAfterAPartDeliveryAFreshRequestGetsAnotherCopy(t *testing.T) {
	p := &fakePlayer{arrived: map[string]bool{"alice": true}, works: map[string]bool{"bob": true}}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := newFB(p, fd)
	if w := do(fb, "bytes=5000-", false); w.Code != 502 || fd.n() != 0 {
		t.Errorf("a later part must not move the file: %d find=%d", w.Code, fd.n())
	}
	if w := do(fb, "", false); w.Code != 200 || fd.n() != 1 || p.tried() != "alice,alice,bob" {
		t.Errorf("%d find=%d tried=%s", w.Code, fd.n(), p.tried())
	}
}

func TestFallbackNoSubstitutionWhenRequestCancelled(t *testing.T) {
	p := &fakePlayer{}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	w := do(newFB(p, fd), "", true)
	if w.Code != 502 || fd.n() != 0 || p.tried() != "alice" {
		t.Errorf("%d find=%d tried=%s", w.Code, fd.n(), p.tried())
	}
}

func TestFallbackAtMostTwoMovesPerRequest(t *testing.T) {
	p := &fakePlayer{}
	fd := &finder{copies: []library.Copy{copyOf("bob"), copyOf("carol"), copyOf("dave"), copyOf("erin")}}
	fb := newFB(p, fd)
	w := do(fb, "", false)
	if w.Code != 502 || p.tried() != "alice,bob,carol" {
		t.Errorf("%d tried=%s", w.Code, p.tried())
	}
	// the next request carries on from the copy it is on (carol) with a fresh allowance
	do(fb, "", false)
	if got := p.tried(); !strings.HasPrefix(got, "alice,bob,carol,carol") {
		t.Errorf("tried=%s", got)
	}
}

func TestFallbackNoOtherCopyIs502AndIsNotSearchedAgainWithinTwoMinutes(t *testing.T) {
	p := &fakePlayer{}
	fd := &finder{}
	now := time.Unix(1_800_000_000, 0)
	fb := newFB(p, fd)
	fb.now = func() time.Time { return now }
	w := do(fb, "", false)
	if w.Code != 502 || !strings.Contains(w.Body.String(), "could not be started") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	now = now.Add(time.Minute)
	if w = do(fb, "", false); w.Code != 502 {
		t.Fatal(w.Code)
	}
	if fd.n() != 1 {
		t.Errorf("find calls within 2 min: %d", fd.n())
	}
	now = now.Add(61 * time.Second)
	do(fb, "", false)
	if fd.n() != 2 {
		t.Errorf("after 2 min the search is allowed again: %d", fd.n())
	}
}

func TestFallbackFindErrorIs502(t *testing.T) {
	p := &fakePlayer{}
	fd := &finder{err: errors.New("too many searches")}
	if w := do(newFB(p, fd), "", false); w.Code != 502 {
		t.Errorf("%d", w.Code)
	}
}

func TestUnavailableReportsByCoolingAndWhatIsKnown(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{}, cooling: map[string]string{"alice": "refused"}}
	fd := &finder{}
	now := time.Unix(1_800_000_000, 0)
	fb := newFB(p, fd)
	fb.now = func() time.Time { return now }
	// cooling, nothing known yet: available (the play will look)
	if u, _, _, un := fb.Unavailable("alice", orig); un || u != "alice" {
		t.Errorf("cooling with nothing known: %s %v", u, un)
	}
	// a failing play learns there is no other copy
	do(fb, "", false)
	if _, _, reason, un := fb.Unavailable("alice", orig); !un || reason != "refused" {
		t.Errorf("cooling and none found: %q %v", reason, un)
	}
	// after 2 minutes it is believed no more
	now = now.Add(3 * time.Minute)
	if _, _, _, un := fb.Unavailable("alice", orig); un {
		t.Error("stale none")
	}
	// not cooling: available
	p.mu.Lock()
	p.cooling = nil
	p.mu.Unlock()
	if _, _, _, un := fb.Unavailable("alice", orig); un {
		t.Error("not cooling")
	}
}

func TestUnavailableCoolingWithBytesArrivedLetsThePlayLook(t *testing.T) {
	p := &fakePlayer{cooling: map[string]string{"alice": "x"}, arrived: map[string]bool{"alice": true}}
	if _, _, _, un := newFB(p, &finder{}).Unavailable("alice", orig); un {
		t.Error("a part-delivered cooling file may still be played from another copy")
	}
}

func TestUnavailableReturnsTheChosenCopy(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fb := newFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	do(fb, "", false)
	u, f, _, un := fb.Unavailable("alice", orig)
	if un || u != "bob" || f.Remote != `x\bob.mp3` {
		t.Errorf("%s %+v %v", u, f, un)
	}
}

func TestFallbackConcurrentFailuresShareOneSubstitution(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true, "carol": true}, delay: 5 * time.Millisecond}
	fd := &finder{copies: []library.Copy{copyOf("bob"), copyOf("carol")}, delay: 50 * time.Millisecond}
	fb := newFB(p, fd)
	var wg sync.WaitGroup
	bodies := make([]string, 8)
	codes := make([]int, 8)
	for i := range bodies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := do(fb, "", false)
			bodies[i], codes[i] = w.Body.String(), w.Code
		}(i)
	}
	wg.Wait()
	if fd.n() != 1 {
		t.Errorf("find calls: %d", fd.n())
	}
	for i := range bodies {
		if codes[i] != 200 || bodies[i] != bodies[0] || !strings.Contains(bodies[i], "bob") {
			t.Errorf("%d: %d %q", i, codes[i], bodies[i])
		}
	}
}

func TestFromStart(t *testing.T) {
	for h, want := range map[string]bool{
		"": true, "bytes=0-": true, "bytes=0-99": true, "bytes = 0-": true,
		"bytes=100-": false, "bytes=-500": false,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		if h != "" {
			r.Header.Set("Range", h)
		}
		if got := fromStart(r); got != want {
			t.Errorf("%q: %v, want %v", h, got, want)
		}
	}
}
