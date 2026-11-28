package search

import (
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

func runSame(t *testing.T, cases []sameCase) {
	t.Helper()
	for _, c := range cases {
		path := c.f[strings.LastIndexAny(c.f, `/\`)+1:]
		for _, l := range []int{0, 200} {
			f := library.File{Path: path, Remote: c.f, Length: l}
			if got := SameSong(f, c.cand, l); got != c.same {
				t.Errorf("len %d: %s vs %s: got %v, want %v", l, c.f, c.cand, got, c.same)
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
		{`@@u\Alex Warren\Ordinary\01 Ordinary.flac`, `@@v\x\Alex Warren - Ordinary [Explicit].mp3`, true},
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
