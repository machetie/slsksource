package search

import (
	"github.com/machetie/slsksource/internal/library"
	"testing"
)

func TestMReview(t *testing.T) {
	type c struct {
		name, want, wpath, cand string
		wl, cl                  int
		expect                  bool
	}
	cs := []c{
		{"scene->tagged mp3", `@@a\Alex_Warren-Ordinary_(Wedding_Version)-(075679615237)-SINGLE-16BIT-WEB-FLAC-2025-7SH\01-alex_warren-ordinary_(wedding_version).flac`, "", `@@b\Music\Alex Warren\Ordinary (Wedding Version)\01 Alex Warren - Ordinary (Wedding Version).mp3`, 0, 0, true},
		{"scene->title only in artist folder", `@@a\Alex_Warren-Ordinary_(Wedding_Version)-(075679615237)-SINGLE-16BIT-WEB-FLAC-2025-7SH\01-alex_warren-ordinary_(wedding_version).flac`, "", `@@b\Alex Warren\Ordinary (Wedding Version).mp3`, 0, 0, true},
		{"tagged->scene", `@@a\Music\Alex Warren\Ordinary\02 Ordinary.flac`, "", `@@b\Alex_Warren-Ordinary-WEB-FLAC-2025-7SH\02-alex_warren-ordinary.flac`, 0, 0, true},
		{"album year flac folder->mp3 folder", `@@a\Artist\Album (2025) [FLAC]\05 Title.flac`, "", `@@b\Artist\Album (2025) [MP3]\05 Title.mp3`, 0, 0, true},
		{"album folder renamed", `@@a\Artist\Album (2025) [FLAC]\05 Title.flac`, "", `@@b\Artist\Album Deluxe Edition\05 Title.mp3`, 0, 0, true},
		{"album folder only, no artist in cand path", `@@a\Artist\Album (2025) [FLAC]\05 Title.flac`, "", `@@b\Downloads\Title.mp3`, 0, 0, false},
		{"artist - album folder", `@@a\Music\A\Artist - Album\05 Title.flac`, "", `@@b\mp3\Artist - Album\05 Title.mp3`, 0, 0, true},
		{"compilation want, cand single", `@@a\Various Artists\Hits 2025\05 Title.flac`, "", `@@b\Artist\Single\Title.mp3`, 0, 0, false},
		{"compilation->compilation other", `@@a\Various Artists\Hits 2025\05 Title.flac`, "", `@@b\VA\Summer Hits 2025\11 Title.mp3`, 0, 0, true},
		{"cand has artist in name only, want folder artist", `@@a\Artist\Album\05 Title.flac`, "", `@@b\x\Artist - Title.mp3`, 0, 0, true},
		{"featuring in cand", `@@a\Artist\Album\05 Title.flac`, "", `@@b\Artist\Album\05 Title (feat. Guest).mp3`, 0, 0, false},
		{"remaster tag", `@@a\Artist\Album\05 Title.flac`, "", `@@b\Artist\Album\05 Title (2011 Remaster).mp3`, 0, 0, false},
		{"want title-only with 'live' album legit live both", `@@a\Artist\Live at Wembley\05 Title.flac`, "", `@@b\Artist\Live at Wembley\05 Title.mp3`, 0, 0, true},
		{"cand other artist same title, artist word in album", `@@a\Artist\Album\05 Title.flac`, "", `@@b\Other\Album\05 Title.mp3`, 0, 0, true}, // album word shared => false positive
		{"cand other artist, nothing shared", `@@a\Artist\Album\05 Title.flac`, "", `@@b\Other\Else\05 Title.mp3`, 0, 0, false},
		{"unicode", `@@a\Sigur Rós\( )\01 Untitled.flac`, "", `@@b\Sigur Ros\( )\01 Untitled.mp3`, 0, 0, true},
		{"The prefix", `@@a\The Beatles\Abbey Road\05 Something.flac`, "", `@@b\Beatles\Abbey Road\05 Something.mp3`, 0, 0, true},
		{"stem with artist both, cand folder no artist", `@@a\x\01-artist-title.flac`, "", `@@b\y\Title.mp3`, 0, 0, true},
	}
	for _, k := range cs {
		ff := library.File{Path: k.want[lastB(k.want)+1:], Remote: k.want, Length: k.wl}
		got := SameSong(ff, k.cand, k.cl)
		t.Logf("%-50s got=%v want=%v", k.name, got, k.expect)
	}
}
func lastB(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '\\' {
			return i
		}
	}
	return -1
}
