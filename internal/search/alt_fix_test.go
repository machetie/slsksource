package search

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

// sameCase is one pair of remote paths and whether SameSong must call them the
// same recording. f's shown name is the last part of its remote path.
type sameCase struct {
	f, cand string
	same    bool
}

// releaseArtistOf is what the library's release name would say about the
// artist of a remote path in these tests: the first folder under the user
// that says something ("Music", "Various Artists", "Best of 2023" and one
// letter junk folders do not), else the artist before the dash of the file
// name. "" when nothing names one.
func releaseArtistOf(remote string) string {
	parts := strings.Split(remote, `\`)[1:]
	for _, d := range parts[:len(parts)-1] {
		if hasAny(tokensOf(d), "various", "va", "soundtrack", "ost", "compilation") {
			return ""
		}
		if d == "Artist" || (len(d) > 1 && !genericPhrase(tokensOf(d))) {
			return d
		}
	}
	name := strings.TrimSuffix(parts[len(parts)-1], filepath.Ext(parts[len(parts)-1]))
	if i := strings.Index(name, " - "); i > 0 {
		return strings.TrimLeft(name[:i], "0123456789 -")
	}
	return ""
}

func runSame(t *testing.T, cases []sameCase) {
	t.Helper()
	for _, c := range cases {
		path := c.f[strings.LastIndexAny(c.f, `/\`)+1:]
		var artists []string
		if a := releaseArtistOf(c.f); a != "" {
			artists = []string{a}
		}
		for _, l := range []int{0, 200} {
			f := library.File{Path: path, Remote: c.f, Length: l}
			if got := SameSongBy(artists, f, c.cand, l); got != c.same {
				t.Errorf("len %d: %v: %s vs %s: got %v, want %v", l, artists, c.f, c.cand, got, c.same)
			}
		}
	}
}

// A: different songs that were accepted.
func TestSameSongRefusesOtherArtistsAndVersions(t *testing.T) {
	runSame(t, []sameCase{
		// 1. a bare title of any length needs the artist in the other copy
		{`@@u\Music\Adele\21\05 Someone Like You.flac`, `@@v\x\Van Morrison\Someone Like You.mp3`, false},
		{`@@u\Music\Paul McCartney\Band on the Run\01 Live and Let Die.flac`, `@@v\Guns N Roses\Use Your Illusion\Live and Let Die.mp3`, false},
		{`@@u\Music\Adele\21\05 Someone Like You.flac`, `@@v\x\Adele\Someone Like You.mp3`, true},
		{`@@u\Music\Adele\21\05 Someone Like You.flac`, `@@v\x\Adele - Someone Like You.mp3`, true},
		// 2. a version named only in a folder of either copy
		{`@@u\Music\Taylor Swift\Fearless\03 Love Story.flac`, `@@v\Taylor Swift\Fearless (Taylor's Version)\03 Love Story.mp3`, false},
		{`@@u\Music\Taylor Swift\Fearless (Taylor's Version)\03 Love Story.flac`, `@@v\Taylor Swift\Fearless\03 Love Story.mp3`, false},
		{`@@u\Music\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (Acapella)\01 Ordinary.mp3`, false},
		{`@@u\Music\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (Lofi)\01 Ordinary.mp3`, false},
		{`@@u\Music\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (Lo-Fi)\01 Ordinary.mp3`, false},
		{`@@u\Music\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (Spanish Version)\01 Ordinary.mp3`, false},
		{`@@u\Music\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary [8D]\01 Ordinary.mp3`, false},
		{`@@u\Music\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (VIP)\01 Ordinary.mp3`, false},
		{`@@u\Bad Bunny\Album (Spanish Version)\01 Titi.flac`, `@@v\Bad Bunny\Album\01 Titi.mp3`, false},
		{`@@u\Bad Bunny\Album (Spanish Version)\01 Titi.flac`, `@@v\Bad Bunny\Album (Spanish Version)\01 Titi.mp3`, true},
		// harmless folder notes do not block
		{`@@u\Music\Alex Warren\Ordinary (2019) [FLAC]\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary [320]\01 Ordinary.mp3`, true},
		{`@@u\Music\Alex Warren\Ordinary (Deluxe)\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (Deluxe Edition)\01 Ordinary.mp3`, true},
		{`@@u\Music\Alex Warren\Ordinary (Remastered)\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (Bonus Tracks)\01 Ordinary.mp3`, true},
		{`@@u\Music\Alex Warren\Ordinary [CD]\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary [WEB]\01 Ordinary.mp3`, true},
		{`@@u\Music\Alex Warren\Ordinary [ABC-1234]\01 Ordinary.flac`, `@@v\Alex Warren\Ordinary (Deluxe Version)\01 Ordinary.mp3`, true},
		// 3. a compilation's album name is not the artist
		{`@@u\Music\Various Artists\Summer Hits\03 Ordinary.flac`, `@@v\Other Guy\Summer Hits\Ordinary.mp3`, false},
		{`@@u\Various Artists\Hits\03 Song Title.flac`, `@@v\x\Hits\Song Title.mp3`, false},
		{`@@u\VA\Hits\03 Song Title.flac`, `@@v\x\Hits\Song Title.mp3`, false},
		{`@@u\Soundtrack\Film\03 Song Title.flac`, `@@v\x\Film\Song Title.mp3`, false},
		// 4. "(With You)" is a title, "(with Bob)" a guest
		{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song (With You).mp3`, false},
		{`@@u\x\Artist - Song (With You).flac`, `@@v\y\Artist - Song.mp3`, false},
		{`@@u\x\Artist - Song (With Me).flac`, `@@v\y\Artist - Song (With You).mp3`, false},
		{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song (with Bob).mp3`, true},
		{`@@u\x\Artist - Song (feat. Bob).flac`, `@@v\y\Artist - Song (with Bob).mp3`, true},
		{`@@u\x\Artist - Song (with Bob).flac`, `@@v\y\Artist - Song.mp3`, true},
		// guest tag outside brackets keeps a trailing part number
		{`@@u\x\Artist - Song feat. Bob Part 2.flac`, `@@v\y\Artist - Song.mp3`, false},
		{`@@u\x\Artist - Song feat. Bob Part 2.flac`, `@@v\y\Artist - Song Part 2.mp3`, true},
		{`@@u\x\Artist - Song feat. Bob Part 2.flac`, `@@v\y\Artist - Song Part 1.mp3`, false},
		{`@@u\x\Artist - Song feat. Bob.flac`, `@@v\y\Artist - Song.mp3`, true},
	})
}

// B: the same recording under ordinary naming.
func TestSameSongAcceptsOrdinaryNaming(t *testing.T) {
	runSame(t, []sameCase{
		{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song (2019).mp3`, true},
		{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song [320kbps].mp3`, true},
		{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song [FLAC].mp3`, true},
		{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song - 2019.mp3`, true},
		{`@@u\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\x\Alex Warren - Ordinary (Official Audio).mp3`, true},
		{`@@u\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\x\Alex Warren - Ordinary (Official Video).mp3`, true},
		{`@@u\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\x\Alex Warren - Ordinary (2025).mp3`, true},
		{`@@u\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\x\Alex Warren - Ordinary (320).mp3`, true},
		// "[Explicit]" is other audio than the clean copy (withdrawn from B)
		{`@@u\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\x\Alex Warren - Ordinary [Explicit].mp3`, false},
		{`@@u\Simon & Garfunkel\Bridge\01 Cecilia.flac`, `@@v\x\Simon and Garfunkel - Cecilia.mp3`, true},
		{`@@u\Artist\Album\Artist - Album - 01 - Song.flac`, `@@v\x\Artist - Song.mp3`, true},
		{`@@u\Artist\Album\Artist - Album - 01 - Song.flac`, `@@v\x\01 - Artist - Song.mp3`, true},
		{`@@u\Billy Joel\Piano Man\02 Captain Jack.flac`, `@@v\x\Billy Joel - Captain Jack.mp3`, true},
		// a year is a song when nothing else is left
		{`@@u\x\Prince - 1999.flac`, `@@v\y\Prince - 2000.mp3`, false},
		{`@@u\x\Prince - 1999.flac`, `@@v\y\Prince - 1999.mp3`, true},
	})
}

// C: behaviour that was already right and must stay.
func TestSameSongKeepsRefusingOtherRecordings(t *testing.T) {
	var cases []sameCase
	for _, v := range []string{"Live", "Cover", "Sped Up", "Slowed", "Remix", "Instrumental", "Karaoke", "Unplugged", "Demo", "Nightcore"} {
		cases = append(cases,
			sameCase{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song (` + v + `).mp3`, false},
			sameCase{`@@u\x\Artist - Song (` + v + `).flac`, `@@v\y\Artist - Song.mp3`, false},
			sameCase{`@@u\x\Artist - Song (` + v + `).flac`, `@@v\y\Artist - Song (` + v + `).mp3`, true})
	}
	cases = append(cases,
		sameCase{`@@u\Artist\Album\05 Song.flac`, `@@v\Artist\Live\05 Song.mp3`, false},
		sameCase{`@@u\Artist\Live\05 Song.flac`, `@@v\Artist\Album\05 Song.mp3`, false},
		sameCase{`@@u\x\Artist - Song Part 1.flac`, `@@v\y\Artist - Song Part 2.mp3`, false},
		sameCase{`@@u\x\Artist - Song 1.flac`, `@@v\y\Artist - Song 2.mp3`, false},
		sameCase{`@@u\x\Artist - Song I.flac`, `@@v\y\Artist - Song II.mp3`, false},
		sameCase{`@@u\x\Artist - Song.flac`, `@@v\y\Artist - Song and Dance.mp3`, false},
		sameCase{`@@u\x\Artist - Love.flac`, `@@v\y\Artist - Love Me Do.mp3`, false},
		sameCase{`@@u\x\Paul McCartney - Live and Let Die.flac`, `@@v\y\Guns N Roses - Live and Let Die.mp3`, false},
		sameCase{`@@u\x\Paul McCartney - Live and Let Die.flac`, `@@v\y\Paul McCartney - Live and Let Die.mp3`, true},
		sameCase{`@@u\Radiohead\OK Computer\02 Paranoid Android.flac`, `@@v\Some Cover Band\Paranoid Android.mp3`, false},
		sameCase{`@@u\Gorillaz\Demon Days\01 Feel Good Inc.flac`, `@@v\Gorillaz\Demon Days\01 Feel Good Inc.mp3`, true},
		sameCase{`@@u\Artist\Alive\01 Alive.flac`, `@@v\Artist\Alive\01 Alive.mp3`, true},
		sameCase{`@@u\Beyonce\Album\01 Halo.flac`, `@@v\x\Beyoncé - Halo.mp3`, true},
		sameCase{`@@u\x\Artist - Song (feat. Bob).flac`, `@@v\y\Artist - Song (with Bob).mp3`, true},
		sameCase{`@@u\x\Artist - Song (with Bob).flac`, `@@v\y\Artist - Song.mp3`, true},
		sameCase{`@@u\x\Artist - Song (feat. Bob).flac`, `@@v\y\Artist - Song.mp3`, true},
		sameCase{`@@u\x\Artist - Song (Club Mix feat. Bob).flac`, `@@v\y\Artist - Song.mp3`, false},
		sameCase{`@@u\x\Artist - Song (Remastered 2009).flac`, `@@v\y\Artist - Song.mp3`, true},
		sameCase{`@@u\x\Artist - Song - Remaster.flac`, `@@v\y\Artist - Song.mp3`, true},
		sameCase{`@@u\x\Taylor Swift - Love Story (Taylor's Version).flac`, `@@v\y\Taylor Swift - Love Story.mp3`, false},
		sameCase{`@@u\x\Taylor Swift - Love Story.flac`, `@@v\y\Taylor Swift - Love Story (Taylor's Version).mp3`, false},
	)
	runSame(t, cases)
}

func TestSameSongOddNamesDoNotPanic(t *testing.T) {
	for _, n := range []string{"", ".flac", `\.flac`, `\\.flac`, "/.flac", `@@u\.flac`, "(.flac", `x\(with.flac`, `x\Song (feat.flac`} {
		for _, c := range []string{"", ".mp3", `\.flac`, `\\.flac`, `x\Song.mp3`} {
			SameSong(library.File{Path: n, Remote: n}, c, 0)
			SameSong(library.File{Path: n}, c, 10)
		}
	}
}

// Round 2: the artist is known, and cand must name it.
func TestSameSongByNeedsTheArtistAsAWholePhrase(t *testing.T) {
	runSame(t, []sameCase{
		{`@@u\Alex Warren\Ordinary.flac`, `@@v\Warren Zeiders\Ordinary.mp3`, false},
		{`@@u\The Band\The Weight.flac`, `@@v\Band of Horses\The Weight.mp3`, false},
		{`@@u\The Band\The Weight.flac`, `@@v\Band\The Weight.mp3`, true},
		{`@@u\The Band\The Weight.flac`, `@@v\The Band\The Weight.mp3`, true},
		{`@@u\Beatles\Help.flac`, `@@v\The Beatles\Help.mp3`, true},
		{`@@u\Taylor Swift\Mine.flac`, `@@v\James Taylor\Mine.mp3`, false},
		{`@@u\Black Sabbath\Paranoid.flac`, `@@v\Black Eyed Peas\Paranoid.mp3`, false},
		{`@@u\Michael Jackson\Beat It.flac`, `@@v\Michael Bolton\Beat It.mp3`, false},
		{`@@u\Adele\Greatest Hits\Hello.flac`, `@@v\Lionel Richie\Greatest Hits\Hello.mp3`, false},
		{`@@u\Adele\Best Of\Hello.flac`, `@@v\Lionel Richie\Best Of\Hello.mp3`, false},
		{`@@u\Adele\Gold\Hello.flac`, `@@v\Lionel Richie\Gold\Hello.mp3`, false},
		{`@@u\UB40\Red Red Wine.flac`, `@@v\Neil Diamond\Red Red Wine.mp3`, false},
		{`@@u\UB40\Red Red Wine.flac`, `@@v\UB40\Red Red Wine.mp3`, true},
		{`@@u\Bad Company\Bad Company.flac`, `@@v\Foo\Bad Company.mp3`, false},
		{`@@u\Bad Company\Bad Company.flac`, `@@v\Bad Company\Bad Company.mp3`, true},
		{`@@u\Heart\Heart of Glass.flac`, `@@v\Blondie\Heart of Glass.mp3`, false},
		{`@@u\Adele\Hello - Interlude.flac`, `@@v\Foo\Hello - Interlude.mp3`, false},
		{`@@u\Adele\Hello - Interlude.flac`, `@@v\Hello - Interlude.mp3`, false},
		{`@@u\Adele\Hello - Interlude.flac`, `@@v\Adele\Hello - Interlude.mp3`, true},
		{`@@u\Metallica\One - Instrumental.flac`, `@@v\Foo\One - Instrumental.mp3`, false},
		{`@@u\Adele\Take Me Home - Country Roads.flac`, `@@v\John Denver\Take Me Home - Country Roads.mp3`, false},
		{`@@u\Beethoven\Symphony 5 - Allegro.flac`, `@@v\Mozart\Symphony 5 - Allegro.mp3`, false},
		{`@@u\Best of 2023\05 Hello.flac`, `@@v\Best of 2024\05 Hello.mp3`, false},
		{`@@u\Top 100 2023\05 Hello.flac`, `@@v\Top 100 2024\05 Hello.mp3`, false},
		{`@@u\Singles\Hello.flac`, `@@v\Lionel\Hello.mp3`, false},
		{`@@u\Music\Hello.flac`, `@@v\Music\Adele\Hello.mp3`, false},
		// accepted residuals: the other copy really names the artist next to another
		{`@@u\Adele\Hello.flac`, `@@v\Lionel Richie\Adele Hits\Hello.mp3`, true},
		{`@@u\Adele\Hello.flac`, `@@v\Lionel Richie\Hello (Adele).mp3`, true},
	})
}

func TestSameSongByRegressionsFixed(t *testing.T) {
	runSame(t, []sameCase{
		{`@@u\Hans Zimmer\Inception Soundtrack\Time.flac`, `@@v\Hans Zimmer\Inception Soundtrack\Time.mp3`, true},
		{`@@u\Hans Zimmer\Inception Soundtrack\Time.flac`, `@@v\Hans Zimmer\Inception OST\01 Time.mp3`, true},
		{`@@u\Hans Zimmer\Inception Soundtrack\Time.flac`, `@@v\Hans Zimmer\Time.mp3`, true},
		{`@@u\Hans Zimmer\Inception Soundtrack\Time.flac`, `@@v\x\Hans Zimmer - Time.mp3`, true},
		{`@@u\Adele\Hello (with The Weeknd).flac`, `@@v\Adele\Hello.mp3`, true},
		{`@@u\Adele\Hello (with The Weeknd).flac`, `@@v\Adele\Hello (feat. The Weeknd).mp3`, true},
		{`@@u\Adele\Hello (with The Roots).flac`, `@@v\Adele\Hello.mp3`, true},
		{`@@u\Adele\Hello (with A Great Big World).flac`, `@@v\Adele\Hello.mp3`, true},
		{`@@u\Adele\Hello (with No Doubt).flac`, `@@v\Adele\Hello.mp3`, true},
		{`@@u\Adele\Hello (with One Direction).flac`, `@@v\Adele\Hello.mp3`, true},
		{`@@u\Adele\Hello (With You).flac`, `@@v\Adele\Hello.mp3`, false},
		{`@@u\Adele\Hello.flac`, `@@v\Adele\Hello (With Me).mp3`, false},
		{`@@u\Adele\Hello.flac`, `@@v\Adele\Hello (With or Without You).mp3`, false},
		{`@@u\Adele\Hello.flac`, `@@v\Adele\Hello (With Love).mp3`, false},
		{`@@u\Taylor Swift\Fearless (Taylor's Version)\03 Love Story.flac`, `@@v\Taylor Swift\Fearless (Taylors Version)\03 Love Story.mp3`, true},
	})
}

func TestSameSongByRefusesVersionNotesInFolders(t *testing.T) {
	var cases []sameCase
	for _, v := range []string{`Album (Spanish Edition)`, `Album (Español)`, `Album (Dub)`, `Album (Reimagined)`, `Album (Redux)`, `Album (Remake)`, `Album (From The Vault)`, `Album (A Capella)`, `Album (Club Mix)`, `Album (Radio Edit)`, `Album (Re-Recorded)`, `Album - Taylor's Version`, `Album Piano Version`, `Album (Explicit)`, `Album (Clean)`, `Album (v2)`} {
		cases = append(cases,
			sameCase{`@@u\Artist\Album\Song.flac`, `@@v\Artist\` + v + `\Song.mp3`, false},
			sameCase{`@@u\Artist\` + v + `\Song.flac`, `@@v\Artist\Album\Song.mp3`, false})
	}
	cases = append(cases,
		sameCase{`@@u\Taylor Swift\Fearless\Love Story.flac`, `@@v\Taylor Swift\Fearless Taylors Version\Love Story.mp3`, false},
		sameCase{`@@u\Artist\Piano Man\Song.flac`, `@@v\Artist\Album\Song.mp3`, true},
		sameCase{`@@u\Artist\Album (Deluxe Edition) [2019] [FLAC]\Song.flac`, `@@v\Artist\Album (Remastered) [CD]\Song.mp3`, true},
		sameCase{`@@u\Artist\Album (30th Anniversary Edition)\Song.flac`, `@@v\Artist\Album [MP3 V0]\Song.mp3`, true},
		sameCase{`@@u\Artist\Album [MP3 V2]\Song.flac`, `@@v\Artist\Album\Song.mp3`, true},
		// file names
		sameCase{`@@u\Artist\Album\Song (v2).flac`, `@@v\Artist\Album\Song.mp3`, false},
		sameCase{`@@u\Artist\Album\Song (ver 2).flac`, `@@v\Artist\Album\Song.mp3`, false},
		sameCase{`@@u\Adele\Hello.flac`, `@@v\Adele\Hello (Explicit).mp3`, false},
		sameCase{`@@u\Adele\Hello.flac`, `@@v\Adele\Hello (Clean).mp3`, false},
		sameCase{`@@u\Adele\Hello (Explicit).flac`, `@@v\Adele\Hello.mp3`, false},
		sameCase{`@@u\Adele\Hello (Explicit).flac`, `@@v\Adele\Hello (Explicit).mp3`, true},
	)
	runSame(t, cases)
}

func TestReleaseArtists(t *testing.T) {
	for _, c := range []struct {
		name string
		want []string
	}{
		{"Adele - 21 [FLAC]", []string{"Adele"}},
		{"Alex Warren - Ordinary [MP3]", []string{"Alex Warren"}},
		{"Greatest Hits [FLAC]", nil},
		{"Various Artists - Summer Hits [MP3]", nil},
		{"Misc - Daft Punk - Discovery [FLAC]", []string{"Daft Punk"}},
		{"Simon & Garfunkel - Bridge over Troubled Water [FLAC]", []string{"Simon & Garfunkel"}},
		{"AC/DC - Back in Black [FLAC]", []string{"AC/DC"}},
		{"a-ha - Hunting High and Low [MP3]", []string{"a-ha"}},
		{"Adele - 21 (2011) [FLAC]", []string{"Adele"}},
		{"Best of 2023 [MP3]", nil},
		{"Top 100 2023 - Hits [MP3 320]", nil},
		{"UB40 - Labour of Love [FLAC 24-96]", []string{"UB40"}},
		{"Folder Artist - File Artist - Album [FLAC]", []string{"Folder Artist", "File Artist"}},
		{"", nil},
		{"[FLAC]", nil},
	} {
		got := ReleaseArtists(c.name)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%q: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSameSongByUsesReleaseNameArtists(t *testing.T) {
	f := library.File{Path: "01 Cecilia.flac", Remote: `@@u\Simon & Garfunkel\Bridge\01 Cecilia.flac`}
	artists := ReleaseArtists("Simon & Garfunkel - Bridge over Troubled Water [FLAC]")
	if !SameSongBy(artists, f, `@@v\x\Simon and Garfunkel - Cecilia.mp3`, 0) {
		t.Error("& and and must match")
	}
	if SameSongBy(ReleaseArtists("Greatest Hits [FLAC]"), f, `@@v\x\Simon and Garfunkel - Cecilia.mp3`, 0) {
		t.Error("no artist, no alternate")
	}
	if SameSongBy([]string{"AC/DC"}, library.File{Path: "Thunderstruck.flac"}, `@@v\AC-DC\Thunderstruck.mp3`, 0) != true {
		t.Error("punctuation does not matter")
	}
}

// Without a release name the artist comes from f alone.
func TestSameSongReadsTheArtistFromF(t *testing.T) {
	for _, c := range []struct {
		f, cand string
		same    bool
	}{
		{`@@u\Adele\21\05 Someone Like You.flac`, `@@v\x\Adele\Someone Like You.mp3`, true},
		{`@@u\Adele\21\05 Someone Like You.flac`, `@@v\x\Van Morrison\Someone Like You.mp3`, false},
		{`@@u\Music\Adele\21\05 Someone Like You.flac`, `@@v\x\Van Morrison\Someone Like You.mp3`, false},
		{`@@u\x\Alex Warren - Ordinary.flac`, `@@v\Alex Warren\Ordinary.mp3`, false}, // artist not confirmed by a folder
		{`@@u\Alex Warren\Alex Warren - Ordinary.flac`, `@@v\Alex Warren\Ordinary.mp3`, true},
		{`@@u\Alex Warren\Alex Warren - Ordinary.flac`, `@@v\Warren Zeiders\Ordinary.mp3`, false},
		{`@@u\Music\Hello.flac`, `@@v\Music\Adele\Hello.mp3`, false},
		{`@@u\Best of 2023\05 Hello.flac`, `@@v\Best of 2023\05 Hello.mp3`, false},
		{`@@u\Hans Zimmer\Inception Soundtrack\Time.flac`, `@@v\Hans Zimmer\Time.mp3`, true},
	} {
		f := library.File{Path: c.f[strings.LastIndex(c.f, `\`)+1:], Remote: c.f}
		if got := SameSong(f, c.cand, 0); got != c.same {
			t.Errorf("%s vs %s: got %v, want %v", c.f, c.cand, got, c.same)
		}
	}
}

// The two tags_test cases whose artist only the file name carries: the release
// name says it.
func TestSameSongByGuestNamesWithKnownArtist(t *testing.T) {
	for _, c := range []struct{ f, cand string }{
		{`a\x\01-artist_feat._guest-title.flac`, `b\Artist\Album\01 Artist - Title.mp3`},
		{`a\x\Artist ft. Guest - Title.flac`, `b\y\Artist - Title.mp3`},
	} {
		f := library.File{Path: c.f[strings.LastIndex(c.f, `\`)+1:], Remote: c.f}
		if !SameSongBy([]string{"Artist"}, f, c.cand, 0) {
			t.Errorf("%s vs %s: want true", c.f, c.cand)
		}
	}
}

func TestAlternatesWithoutAnArtistSearchesNothing(t *testing.T) {
	d := &answering{resp: altResp()}
	s := scriptedSearcher(t, d)
	for _, release := range []string{"Greatest Hits [FLAC]", "Various Artists - Summer Hits [MP3]", ""} {
		got, err := s.AlternatesOf(context.Background(), release, library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`}, nil)
		if got != nil || err != nil {
			t.Errorf("%q: %v %v", release, got, err)
		}
	}
	if got, err := s.Alternates(context.Background(), library.File{Path: "01 Song.flac", Remote: `a\01 Song.flac`}, nil); got != nil || err != nil {
		t.Errorf("Alternates: %v %v", got, err)
	}
	if len(d.texts) != 0 {
		t.Errorf("searches: %q", d.texts)
	}
}

func TestAlternatesReadsTheArtistFromF(t *testing.T) {
	d := &answering{resp: altResp()}
	s := scriptedSearcher(t, d)
	f := library.File{Path: "01 Song.flac", Remote: `a\Artist\Album\01 Song.flac`}
	got, err := s.Alternates(context.Background(), f, nil)
	if err != nil || len(got) != 4 {
		t.Errorf("%v %v", users(got), err)
	}
}
