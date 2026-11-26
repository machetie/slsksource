package search

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

type answering struct {
	mu    sync.Mutex
	texts []string
	resp  []slskd.Response
	err   error
}

func (a *answering) Search(ctx context.Context, text string, quiet time.Duration, limit int) ([]slskd.Response, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.texts = append(a.texts, text)
	return a.resp, a.err
}

func TestFileStemIsTheNameWithoutExtensionAndTrackNumber(t *testing.T) {
	for in, want := range map[string]string{
		`@@x\Music\Metallica\03 - Fade To Black.flac`: "fade to black",
		`03. Fade_To_Black.FLAC`:                      "fade to black",
		`1-05 Nothing Else Matters.mp3`:               "nothing else matters",
		`Artist - Title (Live).flac`:                  "artist title live",
		`1999.flac`:                                   "1999",
	} {
		if got := fileStem(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestFindFileTakesSameNameSameExtensionAndSizeWithinOnePercentBestFirst(t *testing.T) {
	f := library.File{Path: "03 - Fade To Black.flac", Remote: `a\03 - Fade To Black.flac`, Size: 10_000_000}
	d := &answering{resp: []slskd.Response{
		{Username: "queued", HasFreeUploadSlot: false, UploadSpeed: 9_000_000, Files: []slskd.File{{Filename: `x\Fade To Black.flac`, Size: 10_000_000}}},
		{Username: "slow", HasFreeUploadSlot: true, UploadSpeed: 100, Files: []slskd.File{{Filename: `x\1-03 Fade_to_Black.flac`, Size: 10_050_000}}},
		{Username: "fast", HasFreeUploadSlot: true, UploadSpeed: 5_000, Files: []slskd.File{{Filename: `y\fade to black.flac`, Size: 10_000_000}}},
		{Username: "toobig", HasFreeUploadSlot: true, Files: []slskd.File{{Filename: `x\Fade To Black.flac`, Size: 10_200_000}}},
		{Username: "otherext", HasFreeUploadSlot: true, Files: []slskd.File{{Filename: `x\Fade To Black.mp3`, Size: 10_000_000}}},
		{Username: "othersong", HasFreeUploadSlot: true, Files: []slskd.File{{Filename: `x\Fade To Black Live.flac`, Size: 10_000_000}}},
	}}
	s := scriptedSearcher(t, d)
	got, err := s.FindFile(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	var users []string
	for _, c := range got {
		users = append(users, c.User)
		if c.File.Path != f.Path {
			t.Errorf("%s: the file keeps the name Ether knows: %q", c.User, c.File.Path)
		}
	}
	if len(users) != 2 || users[0] != "fast" || users[1] != "queued" {
		t.Errorf("only the same size in bytes, free slot first: %v", users)
	}
	if len(d.texts) != 1 || d.texts[0] != "fade to black" {
		t.Errorf("one search for the name as words: %q", d.texts)
	}
}

func TestFindFileSpendsTheSearchBudgetAndNeverSearchesWithoutIt(t *testing.T) {
	f := library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`, Size: 1000}
	d := &answering{}
	s := scriptedSearcher(t, d)
	s.Budget, s.Window = 1, time.Hour
	if _, err := s.FindFile(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FindFile(context.Background(), f); !errors.Is(err, ErrTooManySearches) {
		t.Fatalf("budget spent: %v", err)
	}
	if len(d.texts) != 1 {
		t.Errorf("no search beyond the budget: %q", d.texts)
	}
	// A search that never reached Soulseek is given back.
	d2 := &answering{err: fmt.Errorf("%w: %w", slskd.ErrNotStarted, slskd.ErrUnreachable)}
	s2 := scriptedSearcher(t, d2)
	s2.Budget, s2.Window = 1, time.Hour
	_, _ = s2.FindFile(context.Background(), f)
	d2.err = nil
	if _, err := s2.FindFile(context.Background(), f); err != nil {
		t.Errorf("an unreachable slskd costs no budget: %v", err)
	}
}
