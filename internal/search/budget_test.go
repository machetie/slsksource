package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// posting is a fake slskd that counts the searches that reach it and answers
// each with err, or with one folder when err is nil.
type posting struct {
	mu    sync.Mutex
	posts int
	err   error
	resp  []slskd.Response
}

func (p *posting) Search(ctx context.Context, text string, quiet time.Duration, limit int) ([]slskd.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts++
	if p.err != nil {
		return nil, p.err
	}
	if p.resp != nil {
		return p.resp, nil
	}
	return []slskd.Response{{Username: "u", HasFreeUploadSlot: true, Files: []slskd.File{{Filename: `Music\Artist\Album\01 Song.flac`, Size: 1000}}}}, nil
}

func (p *posting) set(err error) {
	p.mu.Lock()
	p.err = err
	p.mu.Unlock()
}

func (p *posting) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.posts
}

func notStarted(cause error) error { return fmt.Errorf("%w: %w", slskd.ErrNotStarted, cause) }

// threeVariants is a query that goes out as three side-by-side searches.
func threeVariants(i int) string {
	return fmt.Sprintf("Artist%d - Song (Remastered 2011) (feat. X)", i)
}

func TestSearchesSlskdRefusedLeaveTheBudgetUntouched(t *testing.T) {
	for name, cause := range map[string]error{
		"409":     fmt.Errorf("slskd answered 409: %w", slskd.ErrNotConnected),
		"500":     errors.New("slskd answered 500"),
		"refused": slskd.ErrUnreachable,
	} {
		d := &posting{err: notStarted(cause)}
		s := scriptedSearcher(t, d)
		s.Budget, s.Window = 24, time.Hour
		clock := time.Unix(1_800_000_000, 0)
		s.Now = func() time.Time { return clock }
		for i := 0; i < 8; i++ {
			if _, err := s.Releases(context.Background(), threeVariants(i), "playback"); err == nil || errors.Is(err, ErrTooManySearches) {
				t.Fatalf("%s: query %d: want slskd's error, got %v", name, i, err)
			}
		}
		d.set(nil)
		clock = clock.Add(6 * time.Second) // the 5 s in which a not-connected slskd is believed
		if got, err := s.Releases(context.Background(), threeVariants(100), "playback"); err != nil || len(got) == 0 {
			t.Errorf("%s: the next query is answered at once: %d releases, %v", name, len(got), err)
		}
	}
}

func TestASearchSlskdAcceptedIsNotGivenBackWhenALaterCallFails(t *testing.T) {
	// Not wrapped in ErrNotStarted: the POST worked, a later call failed.
	d := &posting{err: fmt.Errorf("slskd answered 429 to GET: %w", slskd.ErrBusy)}
	s := scriptedSearcher(t, d)
	s.Budget, s.Window = 1, time.Hour
	if _, err := s.Releases(context.Background(), "artist song", "playback"); !errors.Is(err, slskd.ErrBusy) {
		t.Fatalf("%v", err)
	}
	if _, err := s.Releases(context.Background(), "other song", "playback"); !errors.Is(err, ErrTooManySearches) {
		t.Errorf("the slot of a search slskd accepted stays taken: %v", err)
	}
	// The same for the rescue search.
	f := library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`, Size: 1000}
	d2 := &posting{err: slskd.ErrUnreachable}
	s2 := scriptedSearcher(t, d2)
	s2.Budget, s2.Window = 1, time.Hour
	_, _ = s2.FindFile(context.Background(), f)
	if _, err := s2.FindFile(context.Background(), f); !errors.Is(err, ErrTooManySearches) {
		t.Errorf("rescue: %v", err)
	}
}

func TestARefundTakesBackTheSlotOfThatSearchNotTheNewest(t *testing.T) {
	s := &Searcher{Budget: 2, Window: 220 * time.Second}
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	a := s.take(1)
	clock = clock.Add(5 * time.Second)
	b := s.take(1)
	if len(a) != 1 || len(b) != 1 {
		t.Fatal("both slots are free")
	}
	s.refund(a[0]) // the older search failed
	clock = clock.Add(216 * time.Second)
	// The older slot is gone and the newer is still held (t0+5 s is within 220 s of t0+221 s).
	if got := s.take(2); len(got) != 1 {
		t.Errorf("one slot is still held: took %d of 2", len(got))
	}
	s.refund(a[0]) // already given back: nothing more to remove
	s.refund(time.Unix(1, 0))
}

func TestWhileSlskdIsNotConnectedNewSearchesFailAtOnceWithoutPostingOrBudget(t *testing.T) {
	orig := log.Writer()
	var logged bytes.Buffer
	var lmu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) { lmu.Lock(); defer lmu.Unlock(); return logged.Write(p) }))
	defer log.SetOutput(orig)
	d := &posting{err: notStarted(fmt.Errorf("slskd answered 409: %w", slskd.ErrNotConnected))}
	s := scriptedSearcher(t, d)
	s.Budget, s.Window = 4, time.Hour
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	ctx := context.Background()
	if _, err := s.Releases(ctx, threeVariants(1), "playback"); !errors.Is(err, slskd.ErrNotConnected) {
		t.Fatalf("%v", err)
	}
	first := d.count()
	if first != 3 {
		t.Fatalf("the first request posts its variants: %d", first)
	}
	for i := 2; i < 12; i++ {
		if _, err := s.Releases(ctx, threeVariants(i), "playback"); !errors.Is(err, slskd.ErrNotConnected) {
			t.Fatalf("query %d: %v", i, err)
		}
	}
	if _, err := s.FindFile(ctx, library.File{Path: "01 Song.flac", Size: 1000}); !errors.Is(err, slskd.ErrNotConnected) {
		t.Errorf("the rescue search too: %v", err)
	}
	if d.count() != first {
		t.Errorf("no search reached slskd while it is not connected: %d posts", d.count())
	}
	// After the window the next request asks slskd again.
	clock = clock.Add(6 * time.Second)
	if _, err := s.Releases(ctx, threeVariants(50), "playback"); !errors.Is(err, slskd.ErrNotConnected) {
		t.Fatalf("%v", err)
	}
	if d.count() == first {
		t.Error("the first request after the window probes slskd")
	}
	// slskd is back: a search succeeds and the budget was never spent.
	d.set(nil)
	clock = clock.Add(6 * time.Second)
	if got, err := s.Releases(ctx, threeVariants(60), "playback"); err != nil || len(got) == 0 {
		t.Fatalf("after the probe: %d, %v", len(got), err)
	}
	if got, err := s.Releases(ctx, threeVariants(61), "playback"); err != nil || len(got) == 0 {
		t.Errorf("and the next one is not blocked: %d, %v", len(got), err)
	}
	lmu.Lock()
	text := logged.String()
	lmu.Unlock()
	if n := strings.Count(text, "searches fail until it is"); n != 1 {
		t.Errorf("the start of the condition is logged once: %d\n%s", n, text)
	}
	if n := strings.Count(text, "connected to Soulseek again"); n != 1 {
		t.Errorf("its end is logged once: %d\n%s", n, text)
	}
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestFindFileReturnsMoreThanThreeBestFirstAndOnlyIdenticalCopies(t *testing.T) {
	f := library.File{Path: "03 - Fade To Black.flac", Size: 10_000_000}
	var resp []slskd.Response
	for i := 0; i < 15; i++ {
		resp = append(resp, slskd.Response{
			Username: fmt.Sprintf("u%02d", i), HasFreeUploadSlot: true, UploadSpeed: int64(1000 + i),
			Files: []slskd.File{{Filename: `x\Fade To Black.flac`, Size: 10_000_000}},
		})
	}
	resp = append(resp, slskd.Response{Username: "close", HasFreeUploadSlot: true, UploadSpeed: 1 << 30,
		Files: []slskd.File{{Filename: `x\Fade To Black.flac`, Size: 10_000_001}}})
	s := scriptedSearcher(t, &answering{resp: resp})
	got, err := s.FindFile(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 12 {
		t.Fatalf("enough are returned for the caller to drop the known ones: %d", len(got))
	}
	for i, c := range got {
		if want := fmt.Sprintf("u%02d", 14-i); c.User != want {
			t.Errorf("best first: %d is %s, want %s", i, c.User, want)
		}
	}
}

func TestAFinishedSearchDropsItsRawResponses(t *testing.T) {
	s := scriptedSearcher(t, &posting{})
	if _, err := s.Releases(context.Background(), "artist album", "playback"); err != nil {
		t.Fatal(err)
	}
	e := s.entries["artist album"]
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.results) != 0 || len(e.errs) != 0 || len(e.releases) == 0 {
		t.Errorf("results %d, errs %d, releases %d", len(e.results), len(e.errs), len(e.releases))
	}
}

func TestStaleEntriesArePrunedByAnyRequestAndByATimer(t *testing.T) {
	s := scriptedSearcher(t, &posting{})
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	ctx := context.Background()
	for _, q := range []string{"one album", "two album"} {
		if _, err := s.Releases(ctx, q, "playback"); err != nil {
			t.Fatal(err)
		}
	}
	clock = clock.Add(3 * time.Minute)
	// A repeat of a query that is still cached prunes the others: no new query is needed.
	if _, err := s.Releases(ctx, "one album", "playback"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	n := len(s.entries)
	s.mu.Unlock()
	if n != 1 {
		t.Errorf("only the fresh entry is kept: %d", n)
	}
	// An idle service: the timer set when the search finished does it.
	idle := scriptedSearcher(t, &posting{})
	idle.Fresh = 30 * time.Millisecond
	if _, err := idle.Releases(ctx, "three album", "playback"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		idle.mu.Lock()
		n = len(idle.entries)
		idle.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("an idle searcher still holds %d entries", n)
}

func TestRetryAfterIsUntilASearchFitsAgain(t *testing.T) {
	s := &Searcher{Budget: 2, Window: 220 * time.Second}
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	s.take(1)
	if got := s.RetryAfter(); got != 0 {
		t.Fatalf("room left, yet %s", got)
	}
	clock = clock.Add(20 * time.Second)
	s.take(1)
	if got := s.RetryAfter(); got != 200*time.Second {
		t.Fatalf("spent: %s, want 200s", got)
	}
	clock = clock.Add(200 * time.Second)
	if got := s.RetryAfter(); got != 0 || len(s.take(1)) != 1 {
		t.Fatalf("after the wait a search must fit, got %s", got)
	}
}
