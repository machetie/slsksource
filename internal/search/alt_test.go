package search

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

func wantFile(path, remote string, length int) library.File {
	return library.File{Path: path, Remote: remote, Size: 1000, Length: length}
}

func TestSameSongOtherFormatAndSize(t *testing.T) {
	f := wantFile("01-alex_warren-ordinary_(wedding_version).flac", "", 0)
	// f's name carries no folder to confirm its artist: the caller (the release name) says it.
	if !SameSongBy([]string{"Alex Warren"}, f, `Music\Alex Warren\Alex Warren - Ordinary (Wedding Version).mp3`, 0) {
		t.Error("same words, other format, must match")
	}
}

func TestSameSongArtistOnlyInFolder(t *testing.T) {
	f := wantFile("Alex Warren - Ordinary.flac", `x\Alex Warren - Ordinary.flac`, 0)
	if !SameSongBy([]string{"Alex Warren"}, f, `music\Alex Warren\You'll Be Alright, Kid\05 Ordinary.mp3`, 0) {
		t.Error("candidate with artist in folder must match")
	}
	r := wantFile("05 Ordinary.flac", `music\Alex Warren\Album\05 Ordinary.flac`, 0)
	if !SameSong(r, "Alex Warren - Ordinary.mp3", 0) {
		t.Error("reverse direction must match")
	}
}

func TestSameSongDifferentVersionNeverMatches(t *testing.T) {
	for _, v := range []string{"Wedding Version", "Live", "Remix", "Acoustic", "Instrumental", "Karaoke"} {
		plain := wantFile("Ordinary.flac", `a\Ordinary.flac`, 0)
		ver := fmt.Sprintf("Ordinary (%s)", v)
		if SameSong(plain, `b\`+ver+".mp3", 0) {
			t.Errorf("plain wanted, %q offered", v)
		}
		vf := wantFile(ver+".flac", `a\`+ver+".flac", 0)
		if SameSong(vf, `b\Ordinary.mp3`, 0) {
			t.Errorf("%q wanted, plain offered", v)
		}
		// artist-prefixed forms
		if SameSong(wantFile("Alex Warren - Ordinary.flac", `a\Alex Warren - Ordinary.flac`, 0), `b\Alex Warren - `+ver+".mp3", 0) {
			t.Errorf("artist form: plain wanted, %q offered", v)
		}
		if SameSong(wantFile("Alex Warren - "+ver+".flac", `a\Alex Warren - `+ver+".flac", 0), `b\Alex Warren - Ordinary.mp3`, 0) {
			t.Errorf("artist form: %q wanted, plain offered", v)
		}
	}
}

// False-positive probes: a folder that says "live"/"remix" etc.
func TestSameSongFolderWordsDoNotMakeAnotherRecordingTheSame(t *testing.T) {
	plain := wantFile("Ordinary.flac", `Alex Warren\Album\Ordinary.flac`, 0)
	for _, dir := range []string{"Live", "Remixes", "Live Lounge", "Acoustic Sessions", "Instrumentals", "Karaoke Hits", "Alex Warren - Live at Wembley"} {
		t.Run(dir, func(t *testing.T) {
			if SameSong(plain, `x\`+dir+`\Ordinary.mp3`, 0) {
				t.Errorf("FALSE POSITIVE: studio track accepted for candidate in folder %q", dir)
			}
		})
	}
	live := wantFile("Ordinary.flac", `Alex Warren\Live Lounge\Ordinary.flac`, 0)
	for _, c := range []string{`x\Ordinary.mp3`, `x\Alex Warren\Ordinary.mp3`, `x\Studio\Ordinary.mp3`} {
		// wanted file sits in a Live Lounge folder: a candidate with no such word is a different recording only if it is the studio one;
		// the code cannot know. Report rather than assert for the plain-name case.
		t.Logf("wanted in Live Lounge folder vs %q: %v", c, SameSong(live, c, 0))
	}
	// A candidate that adds a version word in its own file name, wanted folder says live: wanted file's folder says "live", the candidate's file says "live" too (same recording).
	if !SameSong(live, `x\Ordinary (Live).mp3`, 0) {
		t.Log("note: wanted in a Live folder, candidate says (Live) in its name: not matched (conservative)")
	}
	// The version word only in an unrelated position (title word)
	if SameSong(wantFile("Live Forever.flac", `a\Live Forever.flac`, 0), `b\Forever.mp3`, 0) {
		t.Error("Live Forever vs Forever")
	}
	if SameSong(wantFile("Ordinary.flac", `a\Ordinary.flac`, 0), `b\Ordinary Live.mp3`, 0) {
		t.Error("Ordinary vs Ordinary Live")
	}
	// Wanted file's folder carries a word the candidate's file name adds.
	if SameSong(wantFile("Ordinary.flac", `Remix Collection\Ordinary.flac`, 0), `b\Ordinary Remix.mp3`, 0) != true {
		t.Log("note: folder says remix, candidate file says Remix: not matched")
	}
	// Studio wanted, in folder named after the artist; candidate has live in the artist folder but file plain.
	if SameSong(wantFile("Ordinary.flac", `Alex Warren\Ordinary.flac`, 0), `Alex Warren Live\Ordinary.mp3`, 0) {
		t.Error("FALSE POSITIVE: candidate folder 'Alex Warren Live'")
	}
}

func TestSameSongLengths(t *testing.T) {
	f := wantFile("Song.flac", `a\Artist\Song.flac`, 200)
	if SameSong(f, `b\Artist\Song.mp3`, 206) {
		t.Error("6 s apart must differ")
	}
	if SameSong(f, `b\Artist\Song.mp3`, 194) {
		t.Error("6 s apart (shorter) must differ")
	}
	if !SameSong(f, `b\Artist\Song.mp3`, 205) || !SameSong(f, `b\Artist\Song.mp3`, 195) {
		t.Error("5 s apart is the same")
	}
	if !SameSong(f, `b\Artist\Song.mp3`, 0) {
		t.Error("unknown candidate length does not block")
	}
	g := wantFile("Song.flac", `a\Artist\Song.flac`, 0)
	if !SameSong(g, `b\Artist\Song.mp3`, 500) {
		t.Error("unknown wanted length does not block")
	}
}

func TestSameSongNeedsAnAudioFileWordsAndNotAnotherSong(t *testing.T) {
	f := wantFile("Alex Warren - Ordinary.flac", `a\Alex Warren - Ordinary.flac`, 0)
	for _, ext := range []string{".jpg", ".cue", ".lrc", ".zip", ".txt", ""} {
		if SameSong(f, `b\Alex Warren - Ordinary`+ext, 0) {
			t.Errorf("%q is not audio", ext)
		}
	}
	if SameSong(f, `b\Alex Warren - Carry You Home.mp3`, 0) {
		t.Error("different song, same artist")
	}
	if SameSong(f, `b\Totally Unrelated.mp3`, 0) {
		t.Error("no word in common")
	}
	if SameSong(f, `b\.mp3`, 0) {
		t.Error("empty name")
	}
}

func TestSameSongIgnoresTrackNumberPunctuationAccentsAndCase(t *testing.T) {
	f := wantFile("07. Sigur Rós - Hoppípolla.flac", `a\07. Sigur Rós - Hoppípolla.flac`, 0)
	for _, c := range []string{
		`x\Sigur Ros - Hoppipolla.mp3`,
		`x\SIGUR_ROS_-_HOPPIPOLLA.MP3`,
		`x\1-12 sigur rós; hoppípolla!.ogg`,
		`x\Sigur Rós - Hoppípolla.M4A`,
	} {
		if !SameSongBy([]string{"Sigur Rós"}, f, c, 0) {
			t.Errorf("%q should match", c)
		}
	}
}

// ---- Alternates ----

type countDaemon struct {
	answering
}

func altResp() []slskd.Response {
	return []slskd.Response{
		{Username: "slowSame", HasFreeUploadSlot: true, UploadSpeed: 10, Files: []slskd.File{{Filename: `Artist\Song.flac`, Size: 900}}},
		{Username: "fastOther", HasFreeUploadSlot: true, UploadSpeed: 9000, Files: []slskd.File{{Filename: `Artist\Song.mp3`, Size: 300}}},
		{Username: "queuedFastSame", HasFreeUploadSlot: false, UploadSpeed: 99999, Files: []slskd.File{{Filename: `Artist\Song.flac`, Size: 800}}},
		{Username: "queuedOther", HasFreeUploadSlot: false, UploadSpeed: 1, Files: []slskd.File{{Filename: `Artist\Song.ogg`, Size: 100}}},
		{Username: "junk", HasFreeUploadSlot: true, Files: []slskd.File{{Filename: `Artist\Song.jpg`, Size: 100}, {Filename: `Artist\Song (Live).mp3`, Size: 100}, {Filename: `Artist\Song.mp3`, Size: 0}}},
	}
}

func users(cs []library.Copy) []string {
	var u []string
	for _, c := range cs {
		u = append(u, c.User)
	}
	return u
}

func TestAlternatesUsesFindFilesKeptAnswersWithoutASecondSearch(t *testing.T) {
	f := library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`, Size: 5000}
	d := &answering{resp: altResp()}
	s := scriptedSearcher(t, d)
	clock := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { return clock }
	if _, err := s.FindFile(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	got, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.texts) != 1 {
		t.Errorf("searches = %d, want 1", len(d.texts))
	}
	if len(got) != 4 {
		t.Errorf("copies: %v", users(got))
	}
	clock = clock.Add(2*time.Minute + time.Second)
	if _, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil); err != nil {
		t.Fatal(err)
	}
	if len(d.texts) != 2 {
		t.Errorf("after 2 minutes the kept answers are stale: searches = %d", len(d.texts))
	}
}

func TestAlternatesSearchesOnceWhenNothingKeptAndOrdersBestFirst(t *testing.T) {
	f := library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`, Size: 5000}
	d := &answering{resp: altResp()}
	s := scriptedSearcher(t, d)
	got, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.texts) != 1 || d.texts[0] != "song" {
		t.Errorf("searches: %q", d.texts)
	}
	// free first; among free, same extension first; then speed
	want := []string{"slowSame", "fastOther", "queuedFastSame", "queuedOther"}
	if strings.Join(users(got), ",") != strings.Join(want, ",") {
		t.Errorf("order %v, want %v", users(got), want)
	}
	for _, c := range got {
		if c.User == "fastOther" {
			if c.File.Remote != `Artist\Song.mp3` || c.File.Size != 300 || c.File.Path != "01 Song.mp3" {
				t.Errorf("candidate fields: %+v", c.File)
			}
		}
		if c.User == "slowSame" && (c.File.Path != "01 Song.flac" || c.File.Size != 900) {
			t.Errorf("%+v", c.File)
		}
	}
	// second call reuses the kept answers
	if _, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil); err != nil || len(d.texts) != 1 {
		t.Errorf("second call: err=%v searches=%d", err, len(d.texts))
	}
}

func TestAlternatesSpeedBreaksTiesAndOneCopyPerUser(t *testing.T) {
	f := library.File{Path: "Song.flac", Remote: `a\Song.flac`, Size: 5000}
	d := &answering{resp: []slskd.Response{
		{Username: "a", HasFreeUploadSlot: true, UploadSpeed: 10, Files: []slskd.File{{Filename: `Artist\Song.mp3`, Size: 1}}},
		{Username: "b", HasFreeUploadSlot: true, UploadSpeed: 500, Files: []slskd.File{{Filename: `Artist\Song.mp3`, Size: 1}}},
		{Username: "multi", HasFreeUploadSlot: true, UploadSpeed: 1, Files: []slskd.File{
			{Filename: `Artist\Song.mp3`, Size: 2}, {Filename: `Artist\Song.flac`, Size: 3}, {Filename: `Artist\Song.ogg`, Size: 4}}},
	}}
	s := scriptedSearcher(t, d)
	got, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(users(got), ",") != "multi,b,a" {
		t.Errorf("same-extension multi first, then speed: %v", users(got))
	}
	if got[0].File.Size != 3 || got[0].File.Path != "Song.flac" {
		t.Errorf("multi's best copy is its flac: %+v", got[0].File)
	}
}

func TestAlternatesHonoursSkip(t *testing.T) {
	f := library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`, Size: 5000}
	d := &answering{resp: altResp()}
	s := scriptedSearcher(t, d)
	got, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, func(u string) bool { return u == "slowSame" || u == "queuedOther" })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(users(got), ",") != "fastOther,queuedFastSame" {
		t.Errorf("%v", users(got))
	}
}

func TestAlternatesAtMostMaxRescued(t *testing.T) {
	var resp []slskd.Response
	for i := 0; i < 30; i++ {
		resp = append(resp, slskd.Response{Username: fmt.Sprintf("u%02d", i), Files: []slskd.File{{Filename: `Artist\Song.mp3`, Size: 1}}})
	}
	s := scriptedSearcher(t, &answering{resp: resp})
	got, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", library.File{Path: "Song.flac"}, nil)
	if err != nil || len(got) != maxRescued {
		t.Errorf("err=%v n=%d", err, len(got))
	}
}

func TestAlternatesRespectsBudgetAndNotConnected(t *testing.T) {
	f := library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`, Size: 5000}
	d := &answering{resp: altResp()}
	s := scriptedSearcher(t, d)
	s.Budget, s.Window = 1, time.Hour
	if _, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil); err != nil {
		t.Fatal(err)
	}
	other := library.File{Path: "Other Tune.flac"}
	if _, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", other, nil); !errors.Is(err, ErrTooManySearches) {
		t.Errorf("budget: %v", err)
	}
	if len(d.texts) != 1 {
		t.Errorf("no search past the budget: %d", len(d.texts))
	}

	p := &posting{err: notStarted(fmt.Errorf("409: %w", slskd.ErrNotConnected))}
	s2 := scriptedSearcher(t, p)
	if _, err := s2.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil); !errors.Is(err, slskd.ErrNotConnected) {
		t.Fatalf("first: %v", err)
	}
	n := p.count()
	if _, err := s2.AlternatesOf(context.Background(), "Artist - Album [FLAC]", other, nil); !errors.Is(err, slskd.ErrNotConnected) {
		t.Errorf("second: %v", err)
	}
	if p.count() != n {
		t.Errorf("no further post while not connected: %d -> %d", n, p.count())
	}
}

func TestAlternatesNoDaemonAndEmptyStem(t *testing.T) {
	s := &Searcher{Daemon: func() (Daemon, bool) { return nil, false }, Store: library.NewStore("")}
	if _, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", library.File{Path: "Song.flac"}, nil); err == nil {
		t.Error("no daemon must be an error")
	}
	if got, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", library.File{Path: ""}, nil); got != nil || err != nil {
		t.Errorf("empty: %v %v", got, err)
	}
}

func TestAlternatesStrictSaysWhenNothingCouldBeSearched(t *testing.T) {
	s := scriptedSearcher(t, &answering{})
	f := library.File{Path: ""}
	if _, err := s.AlternatesStrict(context.Background(), "Artist - Album [FLAC]", f, nil); !errors.Is(err, ErrNoQuery) {
		t.Errorf("strict: %v", err)
	}
	if got, err := s.AlternatesOf(context.Background(), "Artist - Album [FLAC]", f, nil); got != nil || err != nil {
		t.Errorf("lenient: %v %v", got, err)
	}
}
