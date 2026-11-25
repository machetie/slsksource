package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

type fakeDaemon struct {
	calls atomic.Int32
	delay time.Duration
	text  atomic.Value
}

func (f *fakeDaemon) Search(ctx context.Context, text string, quiet time.Duration, limit int) ([]slskd.Response, error) {
	f.calls.Add(1)
	f.text.Store(text)
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
	}
	return []slskd.Response{{Username: "u", HasFreeUploadSlot: true, Files: []slskd.File{{Filename: `Music\Artist\Album\01 Song.flac`, Size: 1000}}}}, nil
}

func newSearcher(t *testing.T, d *fakeDaemon) *Searcher {
	return &Searcher{
		Daemon: func() (Daemon, bool) { return d, true },
		Store:  library.NewStore(filepath.Join(t.TempDir(), "r.json")),
	}
}

func TestOneSoulseekSearchPerQuery(t *testing.T) {
	d := &fakeDaemon{delay: 80 * time.Millisecond}
	s := newSearcher(t, d)
	results := make(chan int, 3)
	for i := 0; i < 3; i++ {
		go func() {
			r, _ := s.Releases(context.Background(), "Artist — Album!", "playback")
			results <- len(r)
		}()
	}
	for i := 0; i < 3; i++ {
		if n := <-results; n != 1 {
			t.Fatalf("every caller gets the release, got %d", n)
		}
	}
	if _, err := s.Releases(context.Background(), "artist album", ""); err != nil {
		t.Fatal(err)
	}
	if d.calls.Load() != 1 {
		t.Errorf("three callers and a repeat are one search, got %d", d.calls.Load())
	}
	if got := d.text.Load().(string); got != "artist album" {
		t.Errorf("the query goes out as plain words: %q", got)
	}
	if r, ok := s.Store.Get(mustFirst(t, s).ID); !ok || len(r.Files) != 1 {
		t.Error("an answered release can be listed and opened later")
	}
}

func mustFirst(t *testing.T, s *Searcher) library.Release {
	t.Helper()
	r, err := s.Releases(context.Background(), "artist album", "playback")
	if err != nil || len(r) == 0 {
		t.Fatalf("no release: %v", err)
	}
	return r[0]
}

func TestBackgroundSearchesStayAwayFromSoulseek(t *testing.T) {
	d := &fakeDaemon{}
	s := newSearcher(t, d)
	for _, purpose := range []string{"warmup", "availability", "rescue"} {
		if r, err := s.Releases(context.Background(), "artist album", purpose); err != nil || len(r) != 0 {
			t.Errorf("%s: %v %v", purpose, r, err)
		}
	}
	if d.calls.Load() != 0 {
		t.Errorf("no search for background work, got %d", d.calls.Load())
	}
}

func TestACallerThatGivesUpDoesNotWasteTheSearch(t *testing.T) {
	d := &fakeDaemon{delay: 150 * time.Millisecond}
	s := newSearcher(t, d)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Releases(ctx, "artist album", "playback"); err == nil {
		t.Fatal("the impatient caller is told it was too soon")
	}
	time.Sleep(250 * time.Millisecond)
	if r, err := s.Releases(context.Background(), "artist album", "playback"); err != nil || len(r) != 1 {
		t.Fatalf("the search finished for the next caller: %v %v", r, err)
	}
	if d.calls.Load() != 1 {
		t.Errorf("still one search, got %d", d.calls.Load())
	}
}

func TestAWiderSearchRunsBesideTheOneAsked(t *testing.T) {
	cases := map[string][]string{
		"enhypen i want you enhypen remix":         {"enhypen i want you enhypen remix", "enhypen i want you"},
		"metallica load remastered deluxe box set": {"metallica load remastered deluxe box set", "metallica load box set"},
		"daft punk discovery":                      {"daft punk discovery"},
		"remix":                                    {"remix"},
	}
	for q, want := range cases {
		got := Variants(q)
		if len(got) != len(want) {
			t.Errorf("%q: %v", q, got)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%q: %v", q, got)
			}
		}
	}
	d := &fakeDaemon{delay: 60 * time.Millisecond}
	s := newSearcher(t, d)
	started := time.Now()
	r, err := s.Releases(context.Background(), "ENHYPEN - I Want You (ENHYPEN Remix)", "playback")
	if err != nil || len(r) != 1 || len(r[0].Files) != 1 {
		t.Fatalf("both searches answer with the same folder, kept once: %+v %v", r, err)
	}
	if d.calls.Load() != 2 {
		t.Errorf("two searches, got %d", d.calls.Load())
	}
	if took := time.Since(started); took > 110*time.Millisecond {
		t.Errorf("side by side, not one after the other: %s", took)
	}
}

func TestTheSearchBudgetIsNotOverspentAndAnAnswerIsNeverLongerThanTheLimit(t *testing.T) {
	d := &manyDaemon{}
	s := &Searcher{
		Daemon:     func() (Daemon, bool) { return d, true },
		Store:      library.NewStore(filepath.Join(t.TempDir(), "r.json")),
		MaxResults: func() int { return 30 },
		Budget:     3,
	}
	r, err := s.Releases(context.Background(), "one album", "playback")
	if err != nil || len(r) != 30 {
		t.Fatalf("an answer is cut to the limit: %d releases, %v", len(r), err)
	}
	// "two album remix" wants two searches (as asked and wider): 1 + 2 = the budget of 3.
	if _, err := s.Releases(context.Background(), "two album remix", "playback"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Releases(context.Background(), "three album", "playback"); !errors.Is(err, ErrTooManySearches) {
		t.Fatalf("the fourth search is refused, not answered with nothing: %v", err)
	}
	if d.calls.Load() != 3 {
		t.Errorf("three searches reached Soulseek, got %d", d.calls.Load())
	}
	// What was answered before is still served from memory.
	if r, err := s.Releases(context.Background(), "one album", "playback"); err != nil || len(r) != 30 {
		t.Errorf("a remembered answer needs no budget: %d %v", len(r), err)
	}
}

type manyDaemon struct{ calls atomic.Int32 }

func (m *manyDaemon) Search(ctx context.Context, text string, quiet time.Duration, limit int) ([]slskd.Response, error) {
	m.calls.Add(1)
	var out []slskd.Response
	for i := 0; i < 80; i++ {
		out = append(out, slskd.Response{Username: fmt.Sprintf("u%d", i), HasFreeUploadSlot: true, Files: []slskd.File{{Filename: fmt.Sprintf(`Music\Artist\Album %d\01 Song.flac`, i), Size: 1000}}})
	}
	return out, nil
}
