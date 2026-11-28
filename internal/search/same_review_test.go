package search

import (
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

func TestReviewSameSong(t *testing.T) {
	f := func(remote string, l int) library.File {
		return library.File{Path: "Alex Warren/Ordinary/01-alex_warren-ordinary_(wedding_version).flac", Remote: remote, Length: l}
	}
	type c struct {
		name, want, cand string
		wl, cl           int
		expect           bool
	}
	cases := []c{
		{"same other fmt", `@@a\Alex Warren\Ordinary\01-alex_warren-ordinary_(wedding_version).flac`, `@@b\x\Alex Warren - Ordinary (Wedding Version).mp3`, 0, 0, true},
		{"artist in folder", `@@a\Alex Warren\Ordinary\01 Ordinary (Wedding Version).flac`, `@@b\Alex Warren\Ordinary (Wedding Version).mp3`, 0, 0, true},
		{"cover diff artist in file", `@@a\Alex Warren\Ordinary\02 Ordinary.flac`, `@@b\Misc\Someone Else - Ordinary.mp3`, 0, 0, false},
		{"other artist folder only", `@@a\Alex Warren\Ordinary\02 Ordinary.flac`, `@@b\Staind\Ordinary.mp3`, 0, 0, false},
		{"other artist folder, no length", `@@a\Alex Warren\Ordinary\02 Ordinary.flac`, `@@b\Chris Brown\Ordinary.mp3`, 0, 0, false},
		{"live in folder", `@@a\Artist\Album\05 Song.flac`, `@@b\Artist\Live at X\05 Song.flac`, 200, 0, false},
		{"live in folder len", `@@a\Artist\Album\05 Song.flac`, `@@b\Artist\Live at X\05 Song.flac`, 200, 260, false},
		{"remix in folder", `@@a\Artist\Album\05 Song.flac`, `@@b\Artist\Remixes\05 Song.flac`, 0, 0, false},
		{"karaoke folder", `@@a\Artist\Album\05 Song.flac`, `@@b\Karaoke Hits\05 Song.flac`, 0, 0, false},
		{"extra word title", `@@a\Artist\Album\05 Love.flac`, `@@b\Artist\Album\05 Love Me Do.flac`, 0, 0, false},
		{"subset title cover", `@@a\Artist\Album\05 Love Song.flac`, `@@b\Other\05 Love.flac`, 0, 0, false},
		{"remix word in file", `@@a\Artist\Album\05 Song.flac`, `@@b\Artist\Album\05 Song (Remix).flac`, 0, 0, false},
		{"instrumental in file", `@@a\Artist\Album\05 Song.flac`, `@@b\Artist\Album\05 Song (Instrumental).flac`, 0, 0, false},
		{"same title other artist, artist in want file", `@@a\X\05 Artist - Song.flac`, `@@b\Y\Other - Song.flac`, 0, 0, false},
		{"generic title one word", `@@a\Artist\Album\05 Intro.flac`, `@@b\Other\Album2\01 Intro.mp3`, 0, 0, false},           // another artist's song of the same title: refused since the artist is required
		{"same title in album folder words", `@@a\Artist\Heaven\05 Heaven.flac`, `@@b\Other\Heaven\Heaven.mp3`, 0, 0, false}, // idem: only the album name is shared
	}
	for _, k := range cases {
		ff := library.File{Path: k.want[strings_last(k.want)+1:], Remote: k.want, Length: k.wl}
		got := SameSong(ff, k.cand, k.cl)
		t.Logf("%-45s got=%v expect=%v", k.name, got, k.expect)
		if got != k.expect {
			t.Errorf("DIFF %s", k.name)
		}
	}
	_ = f
}
func strings_last(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\\' {
			return i
		}
	}
	return -1
}
