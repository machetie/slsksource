package search

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// scripted answers each search text after its own delay with its own folder.
type scripted struct {
	mu    sync.Mutex
	texts []string
	delay map[string]time.Duration
	files map[string]string
	err   map[string]error
}

func (s *scripted) Search(ctx context.Context, text string, quiet time.Duration, limit int) ([]slskd.Response, error) {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	d, f, err := s.delay[text], s.files[text], s.err[text]
	s.mu.Unlock()
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
	if err != nil {
		return nil, err
	}
	return []slskd.Response{{Username: "u" + text, HasFreeUploadSlot: true, Files: []slskd.File{{Filename: f, Size: 1000}}}}, nil
}

func (s *scripted) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.texts)
}

func scriptedSearcher(t *testing.T, d Daemon) *Searcher {
	return &Searcher{
		Daemon: func() (Daemon, bool) { return d, true },
		Store:  library.NewStore(filepath.Join(t.TempDir(), "r.json")),
	}
}

func TestFirstAnswerComesAtTheDeadlineAndALaterRepeatReturnsMore(t *testing.T) {
	d := &scripted{
		delay: map[string]time.Duration{"artist album remix": 20 * time.Millisecond, "artist album": 400 * time.Millisecond},
		files: map[string]string{`artist album remix`: `Music\Artist\Album Remix\01 A.flac`, `artist album`: `Music\Artist\Album\01 B.flac`},
	}
	s := scriptedSearcher(t, d)
	s.FirstAnswer = 150 * time.Millisecond
	start := time.Now()
	first, err := s.Releases(context.Background(), "Artist - Album (Remix)", "playback")
	took := time.Since(start)
	if err != nil || len(first) != 1 {
		t.Fatalf("what has arrived by the deadline: %d releases, %v", len(first), err)
	}
	if took < 100*time.Millisecond || took > 350*time.Millisecond {
		t.Errorf("answered at the deadline, not at the end of the search: %s", took)
	}
	time.Sleep(450 * time.Millisecond)
	again, err := s.Releases(context.Background(), "artist album remix", "playback")
	if err != nil || len(again) != 2 {
		t.Fatalf("the repeat has what arrived since: %d releases, %v", len(again), err)
	}
	if d.count() != 2 {
		t.Errorf("one search per variant, none for the repeat: %v", d.texts)
	}
}

func TestARepeatWhileTheSearchRunsDoesNotStartAnother(t *testing.T) {
	d := &scripted{delay: map[string]time.Duration{"artist album": 300 * time.Millisecond}, files: map[string]string{"artist album": `Music\Artist\Album\01 B.flac`}}
	s := scriptedSearcher(t, d)
	s.FirstAnswer = 80 * time.Millisecond
	// A caller that gives up before anything has arrived gets no answer at all,
	// never an empty one: Ether would remember "nothing here".
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	got0, err := s.Releases(ctx, "artist album", "playback")
	cancel()
	if err == nil || len(got0) != 0 {
		t.Fatalf("an early caller must see an error, not an empty answer: %d, %v", len(got0), err)
	}
	// A caller that stays is answered when the first results exist, past the deadline.
	for i := 0; i < 2; i++ {
		got, err := s.Releases(context.Background(), "artist album", "playback")
		if err != nil || len(got) != 1 {
			t.Fatalf("waiting callers get the results: %d, %v", len(got), err)
		}
	}
	got, _ := s.Releases(context.Background(), "ARTIST: album", "playback")
	if len(got) != 1 {
		t.Errorf("the finished search answers the repeat: %d", len(got))
	}
	if d.count() != 1 {
		t.Errorf("one search for four requests: %d", d.count())
	}
}

func TestAnAnswerIsReusedForAboutTwoMinutesThenSearchedAgain(t *testing.T) {
	d := &scripted{files: map[string]string{"artist album": `Music\Artist\Album\01 B.flac`}}
	s := scriptedSearcher(t, d)
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	s.Releases(context.Background(), "artist album", "playback")
	clock = clock.Add(119 * time.Second)
	s.Releases(context.Background(), "artist album", "playback")
	if d.count() != 1 {
		t.Fatalf("fresh at 119 s: %d searches", d.count())
	}
	clock = clock.Add(2 * time.Second)
	s.Releases(context.Background(), "artist album", "playback")
	if d.count() != 2 {
		t.Errorf("searched again after two minutes: %d", d.count())
	}
}

func TestBudgetCountsOnlySearchesSentToSlskd(t *testing.T) {
	d := &scripted{
		files: map[string]string{"one": `A\B\01 x.flac`, "two": `A\C\01 x.flac`, "three": `A\D\01 x.flac`, "four": `A\E\01 x.flac`},
		err:   map[string]error{"busy": fmt.Errorf("%w: %w", slskd.ErrNotStarted, slskd.ErrBusy), "down": fmt.Errorf("%w: %w", slskd.ErrNotStarted, slskd.ErrUnreachable)},
	}
	s := scriptedSearcher(t, d)
	s.Budget, s.Window = 2, 220*time.Second
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	ctx := context.Background()
	if _, err := s.Releases(ctx, "busy", "playback"); !errors.Is(err, slskd.ErrBusy) {
		t.Fatalf("slskd refusing is reported: %v", err)
	}
	if _, err := s.Releases(ctx, "down", "playback"); !errors.Is(err, slskd.ErrUnreachable) {
		t.Fatalf("%v", err)
	}
	// Neither reached Soulseek: the budget of 2 is whole.
	for _, q := range []string{"one", "one", "one", "two"} {
		if _, err := s.Releases(ctx, q, "playback"); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := s.Releases(ctx, "three", "playback"); !errors.Is(err, ErrTooManySearches) {
		t.Fatalf("the third real search is refused: %v", err)
	}
	// A cache hit is free even with the budget spent.
	if got, err := s.Releases(ctx, "one", "playback"); err != nil || len(got) != 1 {
		t.Fatalf("cache hit: %d %v", len(got), err)
	}
	clock = clock.Add(221 * time.Second)
	if _, err := s.Releases(ctx, "four", "playback"); err != nil {
		t.Errorf("the window has passed: %v", err)
	}
}

func TestDefaultsAreTheDocumentedOnes(t *testing.T) {
	if DefaultFirstAnswer != 2500*time.Millisecond || DefaultBudget != 24 || DefaultWindow != 220*time.Second || DefaultFresh != 2*time.Minute {
		t.Error("defaults changed")
	}
}

func TestVariantsStripBracketsAndCreditsAndKeepNonASCIIAsTyped(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"Artist - Song (feat. Someone Else)", []string{"artist song feat someone else", "artist song"}},
		{"Artist - Song feat. Someone", []string{"artist song feat someone", "artist song"}},
		{"Artist - Song [Live at Somewhere] (with Guest)", []string{"artist song live at somewhere with guest", "artist song"}},
		{"Artist - Song (Remastered 2011) (feat. X)", []string{"artist song remastered 2011 feat x", "artist song 2011 feat x", "artist song"}},
		{"Dance With Somebody", []string{"dance with somebody"}},
		{"Capcom モンスターハンター3 (tri-)", []string{"Capcom モンスターハンター3 (tri-)", "capcom モンスターハンター3"}},
		{"Beyoncé Halo", []string{"Beyoncé Halo", "beyonce halo"}},
		{"daft punk discovery", []string{"daft punk discovery"}},
	}
	for _, c := range cases {
		got := Variants(c.in)
		if len(got) > 3 {
			t.Errorf("%q: more than three searches: %v", c.in, got)
		}
		if len(got) != len(c.want) {
			t.Errorf("%q: %v, want %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%q: %v, want %v", c.in, got, c.want)
				break
			}
		}
	}
}

func TestNormalizeKeepsMarks(t *testing.T) {
	if got := Normalize("Beyoncé — Halo!"); got != "beyoncé halo" {
		t.Errorf("%q", got)
	}
}

func TestVariantsAddAnASCIIFoldedFormForAccentedLatinLettersOnly(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"Bestia Metálica", []string{"Bestia Metálica", "bestia metalica"}},
		{"MØ Attack of the Ghost Riders", []string{"MØ Attack of the Ghost Riders", "mo attack of the ghost riders"}},
		{"MØ", []string{"MØ", "mo"}},
		{"Sigur Rós Hoppípolla", []string{"Sigur Rós Hoppípolla", "sigur ros hoppipolla"}},
		{"Mötley Crüe Straße", []string{"Mötley Crüe Straße", "motley crue strasse"}},
		{"cafe\u0301 tacvba", []string{"cafe\u0301 tacvba", "cafe tacvba"}}, // decomposed accent
		// Other scripts go out as typed, and their marks are not folded.
		{"Амбисаша 88 чашек кофе", []string{"Амбисаша 88 чашек кофе"}},
		{"Йога Йод", []string{"Йога Йод"}},
		{"The Studio Project ทุกคืน", []string{"The Studio Project ทุกคืน"}},
		{"Capcom モンスターハンター3", []string{"Capcom モンスターハンター3"}},
	}
	for _, c := range cases {
		got := Variants(c.in)
		if len(got) != len(c.want) {
			t.Errorf("%q: %q, want %q", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%q: %q, want %q", c.in, got, c.want)
				break
			}
		}
	}
}

func TestVariantsCutALongQueryToItsFirstSixWordsWithoutBrackets(t *testing.T) {
	long := "SaD Symphony and Metallica Fade To Black (Metallica Tribute Live with Symphony Orchestra)"
	got := Variants(long)
	want := []string{
		"sad symphony and metallica fade to black metallica tribute live with symphony orchestra",
		"sad symphony and metallica fade to",
	}
	if len(got) > 3 || len(got) < 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("%q", got)
	}
	// Eight words or fewer: no cut.
	for _, q := range []string{"one two three four five six seven eight"} {
		for _, v := range Variants(q)[1:] {
			if len(strings.Fields(v)) == 6 {
				t.Errorf("%q: unexpected cut %q", q, v)
			}
		}
	}
	// An accented long query: as typed, the folded form, then the cut one; never more than three.
	acc := "Bestia Metálica Solo Vivirá Una Canción Muy Larga De Verdad"
	got = Variants(acc)
	if len(got) != 3 || got[1] != "bestia metalica solo vivira una cancion muy larga de verdad" || got[2] != "bestia metálica solo vivirá una canción" {
		t.Errorf("%q", got)
	}
}
