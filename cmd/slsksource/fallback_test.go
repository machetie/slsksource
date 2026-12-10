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

	sdk "github.com/braedonsaunders/ether/sdk/go"
	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/search"
)

type fakePlayer struct {
	mu      sync.Mutex
	works   map[string]bool // user -> Attempt answers
	arrived map[string]bool
	cooling map[string]string
	// transient users fail without having been given up on (slskd busy).
	transient map[string]bool
	// users lists who else a user's play asks for the very same file.
	users    map[string][]string
	attempts []string
	delay    time.Duration
	// done lists users whose copy of the file is complete on disk.
	done map[string]bool
}

func (p *fakePlayer) Finished(user string, f library.File) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done[user]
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

func (p *fakePlayer) Cooling(user string, f library.File) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r, ok := p.cooling[user]; ok {
		return r, ok
	}
	// A copy that was tried and failed has been given up on.
	for _, a := range p.attempts {
		if a == user && !p.works[user] && !p.transient[user] {
			return "failed", true
		}
	}
	return "", false
}

func (p *fakePlayer) Users(user string, f library.File) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{user}, p.users[user]...)
}

func (p *fakePlayer) tried() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.attempts, ",")
}

type finder struct {
	mu      sync.Mutex
	release string
	calls   int
	skips   []map[string]bool
	copies  []library.Copy
	err     error
	delay   time.Duration
}

func (fd *finder) find(ctx context.Context, release string, f library.File, skip func(string) bool) ([]library.Copy, error) {
	fd.mu.Lock()
	fd.calls++
	fd.release = release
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
	return library.Copy{User: user, File: library.File{Path: "Song.mp3", Remote: `x\` + user + `.mp3`, Size: 100}}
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
	fb.Play(w, r, "alice", testRelease, orig)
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

// slskd busy, unreachable or slow says nothing about the copy: it stays.
func TestFallbackATransientFailureDoesNotMoveTheFile(t *testing.T) {
	p := &fakePlayer{transient: map[string]bool{"alice": true}}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := newFB(p, fd)
	if w := do(fb, "", false); w.Code != 502 || fd.n() != 0 || p.tried() != "alice" {
		t.Errorf("%d find=%d tried=%s", w.Code, fd.n(), p.tried())
	}
	p.mu.Lock()
	p.works = map[string]bool{"alice": true}
	p.mu.Unlock()
	if w := do(fb, "", false); w.Code != 200 || p.tried() != "alice,alice" {
		t.Errorf("the file itself must answer once it can: %d tried=%s", w.Code, p.tried())
	}
}

// The copy that stood in dies; the file itself can be had again: back to it.
func TestFallbackGoesBackToTheFileWhenItsStandInDies(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := newFB(p, fd)
	if w := do(fb, "", false); w.Code != 200 {
		t.Fatalf("first: %d", w.Code)
	}
	p.mu.Lock()
	p.works = map[string]bool{"alice": true}
	p.cooling = map[string]string{"bob": "gone"}
	p.attempts = nil
	p.mu.Unlock()
	if w := do(fb, "", false); w.Code != 200 || p.tried() != "alice" {
		t.Errorf("%d tried=%s", w.Code, p.tried())
	}
}

// A user the failed copy's own play already asks for the same file is not
// taken as the other copy.
func TestFallbackNeverTakesAUserTheFailedPlayAlreadyAsks(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"carol": true}, users: map[string][]string{"alice": {"bob"}}}
	fd := &finder{copies: []library.Copy{copyOf("bob"), copyOf("carol")}}
	if w := do(newFB(p, fd), "", false); w.Code != 200 || p.tried() != "alice,carol" {
		t.Errorf("%d tried=%s", w.Code, p.tried())
	}
}

func clockFB(p *fakePlayer, fd *finder) (*fallback, *time.Time) {
	now := time.Unix(1_800_000_000, 0)
	fb := newFB(p, fd)
	fb.now = func() time.Time { return now }
	return fb, &now
}

// alice sends bytes, then dies; the next request from the start moves the
// song to bob.
func switchedAfterBytes(t *testing.T) (*fakePlayer, *fallback, *time.Time) {
	p := &fakePlayer{works: map[string]bool{"alice": true, "bob": true}}
	fb, now := clockFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	if w := do(fb, "", false); w.Code != 200 {
		t.Fatal(w.Code)
	}
	*now = now.Add(10 * time.Second)
	p.mu.Lock()
	p.works["alice"] = false
	p.cooling = map[string]string{"alice": "gone"}
	p.mu.Unlock()
	if w := do(fb, "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "bob") {
		t.Fatalf("switch: %d %q", w.Code, w.Body.String())
	}
	return p, fb, now
}

func TestFallbackLaterPartRightAfterAMoveIsRefusedWhenTheOldCopySentBytes(t *testing.T) {
	_, fb, now := switchedAfterBytes(t)
	*now = now.Add(10 * time.Second)
	w := do(fb, "bytes=5-", false)
	if w.Code != 502 || strings.Contains(w.Body.String(), "bytes from") {
		t.Errorf("inside the window: %d %q", w.Code, w.Body.String())
	}
	if w := do(fb, "", false); w.Code != 200 {
		t.Errorf("from the start is served: %d", w.Code)
	}
	*now = now.Add(subGuard)
	if w := do(fb, "bytes=5-", false); w.Code != 200 || !strings.Contains(w.Body.String(), "bob") {
		t.Errorf("after the window: %d %q", w.Code, w.Body.String())
	}
}

func TestFallbackLaterPartIsServedWhenTheOldCopyBytesAreOld(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"alice": true, "bob": true}}
	fb, now := clockFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	do(fb, "", false)
	*now = now.Add(subSent + time.Minute)
	p.mu.Lock()
	p.works["alice"] = false
	p.mu.Unlock()
	do(fb, "", false)
	if w := do(fb, "bytes=5-", false); w.Code != 200 {
		t.Errorf("%d", w.Code)
	}
}

func TestFallbackLaterPartIsServedWhenTheOldCopyNeverSent(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fb, _ := clockFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	if w := do(fb, "", false); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := do(fb, "bytes=5-", false); w.Code != 200 || !strings.Contains(w.Body.String(), "bob") {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
}

// back must not erase a substitute chosen while it was deciding.
func TestFallbackBackKeepsASubstituteChosenMeanwhile(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fb, _ := clockFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	do(fb, "", false) // alice -> bob
	// settled judged carol dead earlier; the entry names bob now.
	u, f := fb.back("alice", orig, "carol", copyOf("carol").File)
	if u != "bob" || f.Remote != `x\bob.mp3` {
		t.Errorf("back returned %s %+v", u, f)
	}
	if cu, _ := fb.current("alice", orig); cu != "bob" {
		t.Errorf("entry now names %s", cu)
	}
	// the copy it names being dead, back clears it and marks it tried.
	if u, _ := fb.back("alice", orig, "bob", copyOf("bob").File); u != "alice" {
		t.Errorf("back to the file: %s", u)
	}
	if !fb.entry("alice", orig).tried["bob"] {
		t.Error("the dead copy is not marked tried")
	}
}

// While a search holds the entry, back leaves it alone and does not wait.
func TestFallbackBackDoesNotWaitForASearch(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fb, _ := clockFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	do(fb, "", false)
	e := fb.entry("alice", orig)
	e.mu.Lock()
	done := make(chan string, 1)
	go func() { u, _ := fb.back("alice", orig, "bob", copyOf("bob").File); done <- u }()
	select {
	case u := <-done:
		if u != "bob" {
			t.Errorf("returned %s", u)
		}
	case <-time.After(2 * time.Second):
		t.Error("back waited for the entry")
	}
	e.mu.Unlock()
}

func TestFallbackConcurrentSettleAndSearchStress(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"alice": true, "bob": true, "carol": true}}
	fd := &finder{copies: []library.Copy{copyOf("bob"), copyOf("carol")}, delay: time.Millisecond}
	fb := newFB(p, fd)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for n := 0; n < 100; n++ {
				switch (i + n) % 4 {
				case 0:
					do(fb, "", false)
				case 1:
					do(fb, "bytes=9-", false)
				case 2:
					fb.Unavailable("alice", orig)
				default:
					p.mu.Lock()
					if n%8 < 4 {
						p.cooling = map[string]string{"bob": "gone"}
					} else {
						p.cooling = nil
					}
					p.mu.Unlock()
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestFallbackSearchErrorIsBelievedBrieflyEmptySearchLonger(t *testing.T) {
	p := &fakePlayer{cooling: map[string]string{"alice": "refused"}}
	fd := &finder{err: errors.New("search slot busy")}
	fb, now := clockFB(p, fd)
	do(fb, "", false)
	if _, _, _, un := fb.Unavailable("alice", orig); !un {
		t.Error("just after an error: unavailable")
	}
	*now = now.Add(subNoneErr - time.Second)
	do(fb, "", false)
	if fd.n() != 1 {
		t.Errorf("searched within 15s: %d", fd.n())
	}
	*now = now.Add(2 * time.Second)
	if _, _, _, un := fb.Unavailable("alice", orig); un {
		t.Error("after 15s an error is not believed")
	}
	do(fb, "", false)
	if fd.n() != 2 {
		t.Errorf("retry after 15s: %d", fd.n())
	}
	// an empty search is believed 2 minutes
	fd.mu.Lock()
	fd.err = nil
	fd.mu.Unlock()
	*now = now.Add(subNoneErr + time.Second)
	do(fb, "", false)
	if fd.n() != 3 {
		t.Fatalf("empty search: %d", fd.n())
	}
	*now = now.Add(time.Minute)
	do(fb, "", false)
	if _, _, _, un := fb.Unavailable("alice", orig); !un || fd.n() != 3 {
		t.Errorf("empty believed for 2 min: un=%v n=%d", un, fd.n())
	}
	*now = now.Add(61 * time.Second)
	if _, _, _, un := fb.Unavailable("alice", orig); un {
		t.Error("after 2 min")
	}
	do(fb, "", false)
	if fd.n() != 4 {
		t.Errorf("after 2 min: %d", fd.n())
	}
}

func TestFallbackNextWithACancelledContextDoesNotSearch(t *testing.T) {
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := newFB(&fakePlayer{}, fd)
	ctx, cancel := context.WithCancel(context.Background())
	e := fb.entry("alice", orig)
	e.mu.Lock() // a search is running; the request waits, then its listener leaves
	done := make(chan bool, 1)
	go func() {
		_, _, ok := fb.next(ctx, "alice", testRelease, orig, "alice", orig)
		done <- ok
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	e.mu.Unlock()
	if ok := <-done; ok || fd.n() != 0 {
		t.Errorf("ok=%v searches=%d", ok, fd.n())
	}
}

// A move made while the old copy's answer is still being written knows of
// the bytes that answer has already sent.
func TestFallbackMoveDuringALiveAnswerKnowsItsBytes(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"alice": true, "bob": true}}
	fb, now := clockFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	e := fb.entry("alice", orig)
	// alice's answer is under way: bytes go out, the request has not returned.
	live := &sentWriter{ResponseWriter: httptest.NewRecorder(), fb: fb, e: e}
	live.Write([]byte("first part from alice"))
	*now = now.Add(5 * time.Second)
	// alice is given up on; a request from the first byte moves the song to bob.
	p.mu.Lock()
	p.works["alice"] = false
	p.mu.Unlock()
	if w := do(fb, "", false); w.Code != 200 || !strings.Contains(w.Body.String(), "bob") {
		t.Fatalf("the move: %d %q", w.Code, w.Body.String())
	}
	if w := do(fb, "bytes=5-", false); w.Code != 502 {
		t.Errorf("a later part right after the move: %d %q", w.Code, w.Body.String())
	}
}

// A refusal is not a song's bytes; a HEAD sends none.
func TestSentWriterCountsOnlySongBytes(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{}}
	fb, _ := clockFB(p, &finder{})
	e := fb.entry("alice", orig)
	w := &sentWriter{ResponseWriter: httptest.NewRecorder(), fb: fb, e: e}
	w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
	w.Write([]byte("range not satisfiable"))
	h := &sentWriter{ResponseWriter: httptest.NewRecorder(), fb: fb, e: e}
	h.WriteHeader(http.StatusOK)
	if !e.sent.IsZero() {
		t.Error("a refusal or a HEAD counted as sent")
	}
	ok := &sentWriter{ResponseWriter: httptest.NewRecorder(), fb: fb, e: e}
	ok.WriteHeader(http.StatusPartialContent)
	ok.Write([]byte("x"))
	if e.sent.IsZero() {
		t.Error("a song's bytes did not count")
	}
}

// An earlier "no other copy" does not stand in the way once a copy was found.
func TestFallbackChoosingACopyForgetsAnEarlierNone(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fd := &finder{}
	fb, now := clockFB(p, fd)
	do(fb, "", false) // nothing found
	*now = now.Add(subNone + time.Second)
	fd.mu.Lock()
	fd.copies = []library.Copy{copyOf("bob")}
	fd.mu.Unlock()
	if w := do(fb, "", false); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	e := fb.entry("alice", orig)
	fb.mu.Lock()
	z := e.none.IsZero()
	fb.mu.Unlock()
	if !z {
		t.Error("none was kept")
	}
}

const testRelease = "Artist - Album [FLAC]"

// The search for another copy is told which release the file is of: its name
// says who the artist is.
func TestFallbackTellsTheSearchTheRelease(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}}
	fd := &finder{copies: []library.Copy{copyOf("bob")}}
	fb := newFB(p, fd)
	if w := do(fb, "", false); w.Code != 200 {
		t.Fatal(w.Code)
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if fd.release != testRelease {
		t.Errorf("release %q", fd.release)
	}
}

func TestOpenAnswers410WhenEveryPeerIsDead(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{}, cooling: map[string]string{"alice": "refused"}}
	fb := newFB(p, &finder{})
	do(fb, "", false) // the play looks for another copy and learns there is none
	_, _, err := fb.OpenRefusal("alice", orig)
	var re *sdk.RouteError
	if !errors.As(err, &re) || re.Status != http.StatusGone || re.Code != "gone" {
		t.Fatalf("want a 410 gone route error, got %v", err)
	}
}

func TestOpenAnswers200WhenAnAlternateIsAlive(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{"bob": true}, cooling: map[string]string{"alice": "refused"}}
	fb := newFB(p, &finder{copies: []library.Copy{copyOf("bob")}})
	// Cooling but nothing is known yet: a rescue or fallback search could still help.
	if _, _, err := fb.OpenRefusal("alice", orig); err != nil {
		t.Fatalf("a file that may still be rescued is not gone: %v", err)
	}
	do(fb, "", false) // moves to bob
	u, _, err := fb.OpenRefusal("alice", orig)
	if err != nil || u != "bob" {
		t.Fatalf("alternate alive: %s %v", u, err)
	}
}

// Slskd's transient states are not a cool-down: they stay what they were.
func TestOpenIsNotGoneWhenOnlyTransient(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{}, transient: map[string]bool{"alice": true}}
	fb := newFB(p, &finder{})
	do(fb, "", false)
	if _, _, err := fb.OpenRefusal("alice", orig); err != nil {
		t.Fatalf("a transient failure must not be 410: %v", err)
	}
}

// A search that failed is believed only briefly and says nothing about the
// file: open stays 502, never a refusal Ether would remember.
func TestOpenStays502WhenTheSearchFailed(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{}, cooling: map[string]string{"alice": "refused"}}
	fb := newFB(p, &finder{err: errors.New("slskd busy")})
	do(fb, "", false)
	_, _, err := fb.OpenRefusal("alice", orig)
	var re *sdk.RouteError
	if !errors.As(err, &re) || re.Status != http.StatusBadGateway {
		t.Fatalf("want 502, got %v", err)
	}
}

// softPlayer says the cool-down followed a refusal by slskd itself.
type softPlayer struct {
	*fakePlayer
	soft bool
}

func (s softPlayer) CoolingSoft(user string, f library.File) bool { return s.soft }

// A pass that failed on slskd's own trouble (HTTP 5xx) is not proof of "gone".
func TestOpenStays502WhenSlskdRefusedTheRequest(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{}, cooling: map[string]string{"alice": "refused"}}
	fb := &fallback{player: softPlayer{p, true}, find: (&finder{}).find}
	do(fb, "", false)
	_, _, err := fb.OpenRefusal("alice", orig)
	var re *sdk.RouteError
	if !errors.As(err, &re) || re.Status != http.StatusBadGateway {
		t.Fatalf("want 502, got %v", err)
	}
	fb = &fallback{player: softPlayer{p, false}, find: (&finder{}).find}
	do(fb, "", false)
	if _, _, err := fb.OpenRefusal("alice", orig); !errors.As(err, &re) || re.Status != http.StatusGone {
		t.Fatalf("want 410 when the peers are dead, got %v", err)
	}
}

// A file with nothing to search for ran no search: not "no other copy".
func TestOpenStays502WhenNothingCouldBeSearched(t *testing.T) {
	p := &fakePlayer{works: map[string]bool{}, cooling: map[string]string{"alice": "refused"}}
	fb := newFB(p, &finder{err: search.ErrNoQuery})
	do(fb, "", false)
	_, _, err := fb.OpenRefusal("alice", orig)
	var re *sdk.RouteError
	if !errors.As(err, &re) || re.Status != http.StatusBadGateway {
		t.Fatalf("want 502, got %v", err)
	}
}

// hangPlayer never delivers: Attempt returns only when its context ends.
type hangPlayer struct{ fakePlayer }

func (p *hangPlayer) Attempt(w http.ResponseWriter, r *http.Request, user string, f library.File) (bool, error) {
	p.mu.Lock()
	p.attempts = append(p.attempts, user)
	p.mu.Unlock()
	<-r.Context().Done()
	return false, errors.New("nothing arrived: " + user)
}

func TestPlayEndsBeforeItsDeadlineWhenNothingArrives(t *testing.T) {
	p := &hangPlayer{}
	fd := &finder{copies: []library.Copy{copyOf("bob")}, delay: 5 * time.Second}
	fb := &fallback{player: p, find: fd.find, budget: 300 * time.Millisecond}
	t0 := time.Now()
	r := httptest.NewRequest("GET", "/play/id/0", nil)
	w := httptest.NewRecorder()
	fb.Play(w, r, "alice", testRelease, orig)
	if took := time.Since(t0); took > 1500*time.Millisecond {
		t.Errorf("Play took %v with a 300ms budget", took)
	}
	if w.Code != 502 || fd.n() > 1 {
		t.Errorf("%d find=%d tried=%s", w.Code, fd.n(), p.tried())
	}
}

// A substitute of another size answers only from the first byte.
func TestSubstituteOfAnotherSizeAnswersNoMidFileRange(t *testing.T) {
	p, fb, now := switchedAfterBytes(t)
	_ = p
	*now = now.Add(2 * time.Minute) // past the guard window
	fb.subs[func() string {
		for k := range fb.subs {
			return k
		}
		return ""
	}()].file.Size = 5000
	w := do(fb, "bytes=9000000-", false)
	if w.Code != 502 || strings.Contains(w.Body.String(), "bob") {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
}

// An entry held by a request is not dropped by the clean-up; an idle one is.
func TestEntryCleanupSparesEntriesInUse(t *testing.T) {
	fb, now := clockFB(&fakePlayer{}, &finder{})
	e := fb.entry("alice", orig)
	e.mu.Lock()
	*now = now.Add(subKeep + time.Hour)
	_ = fb.entry("zed", orig) // runs the clean-up
	fb.mu.Lock()
	_, kept := fb.subs["alice\x00"+orig.Remote]
	fb.mu.Unlock()
	if !kept {
		t.Error("an entry whose lock is held was dropped")
	}
	e.mu.Unlock()
	*now = now.Add(subKeep + time.Hour)
	_ = fb.entry("zed", orig)
	fb.mu.Lock()
	_, kept = fb.subs["alice\x00"+orig.Remote]
	fb.mu.Unlock()
	if kept {
		t.Error("an idle entry was kept")
	}
}

// Back at the file itself, users that failed earlier may be tried again.
func TestBackForgetsEarlierFailures(t *testing.T) {
	fb, _ := clockFB(&fakePlayer{}, &finder{})
	e := fb.entry("alice", orig)
	e.tried["carol"] = true
	e.none, e.noneT = fb.clock(), subNone
	e.user, e.file = "bob", copyOf("bob").File
	fb.back("alice", orig, "bob", copyOf("bob").File)
	if e.tried["carol"] || !e.tried["bob"] || !e.none.IsZero() {
		t.Errorf("tried=%v none=%v", e.tried, e.none)
	}
}
