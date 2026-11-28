package search

import (
	"github.com/machetie/slsksource/internal/library"
	"testing"
)

func TestM2(t *testing.T) {
	type c struct {
		name, want, cand string
		cl               int
	}
	cs := []c{
		{"other artist, no overlap", `@@a\Alex Warren\Ordinary (2025) [FLAC]\02 Ordinary.flac`, `@@b\Staind\Break the Cycle\Ordinary.mp3`, 0},
		{"other artist, shared year/format only", `@@a\Alex Warren\Ordinary (2025) [FLAC]\02 Ordinary.flac`, `@@b\Staind\Hits (2025) [MP3]\02 Ordinary.mp3`, 0},
		{"other artist, album named Ordinary (same word as title)", `@@a\Alex Warren\Ordinary\02 Ordinary.flac`, `@@b\Other\Ordinary\02 Ordinary.mp3`, 0},
		{"same-titled album other artist (Greatest Hits)", `@@a\Queen\Greatest Hits\05 Bohemian Rhapsody.flac`, `@@b\Other Band\Greatest Hits\05 Bohemian Rhapsody.mp3`, 0},
		{"cover by other artist named in file", `@@a\Queen\Greatest Hits\05 Bohemian Rhapsody.flac`, `@@b\Muse\Bohemian Rhapsody.mp3`, 0},
		{"artist in want name, cand title-only in album folder w/o artist", `@@a\x\01-alex_warren-ordinary.flac`, `@@b\Ordinary (2025)\Ordinary.mp3`, 0},
		{"artist in want name, cand title-only in artist folder", `@@a\x\01-alex_warren-ordinary.flac`, `@@b\Alex Warren\Ordinary.mp3`, 0},
		{"artist in want name, cand Artist - Title", `@@a\x\01-alex_warren-ordinary.flac`, `@@b\y\Alex Warren - Ordinary.mp3`, 0},
		{"scene want, cand tagged title-only under artist", `@@a\Alex_Warren-Ordinary_(Wedding_Version)-(075679615237)-SINGLE-16BIT-WEB-FLAC-2025-7SH\01-alex_warren-ordinary_(wedding_version).flac`, `@@b\Alex Warren\Ordinary\Ordinary (Wedding Version).mp3`, 0},
		{"scene want, cand plain Ordinary (no wedding)", `@@a\Alex_Warren-Ordinary_(Wedding_Version)-(075679615237)-SINGLE-16BIT-WEB-FLAC-2025-7SH\01-alex_warren-ordinary_(wedding_version).flac`, `@@b\Alex Warren\Ordinary\01 Ordinary.mp3`, 0},
		{"scene want title-only name? scene files often 'NN-artist-title'", `@@a\VA-Hits_2025-WEB-2025-GRP\05-queen-bohemian_rhapsody.flac`, `@@b\Queen\A Night at the Opera\11 Bohemian Rhapsody.mp3`, 0},
		{"compilation want, cand real album, title-only", `@@a\Various Artists\Now 100\05 Queen - Bohemian Rhapsody.flac`, `@@b\Queen\Opera\11 Bohemian Rhapsody.mp3`, 0},
		{"disc folder", `@@a\Queen\Opera\CD1\05 Bohemian Rhapsody.flac`, `@@b\Queen\Opera\05 Bohemian Rhapsody.mp3`, 0},
		{"remaster in folder only", `@@a\Queen\Opera\05 Bohemian Rhapsody.flac`, `@@b\Queen\Opera (2011 Remaster)\05 Bohemian Rhapsody.mp3`, 0},
		{"feat in want name", `@@a\Artist X\S\01 Song (feat. Y).flac`, `@@b\Artist X\S\01 Song.mp3`, 0},
		{"live in want, studio cand", `@@a\Queen\Live\05 Song.flac`, `@@b\Queen\Studio\05 Song.mp3`, 0},
	}
	for _, k := range cs {
		ff := library.File{Path: k.want[lastB(k.want)+1:], Remote: k.want}
		t.Logf("%-62s got=%v", k.name, SameSong(ff, k.cand, k.cl))
	}
}
