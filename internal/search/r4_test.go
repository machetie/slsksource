package search

import (
	"strings"
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

func r4File(remote string) library.File {
	return library.File{Path: remote[strings.LastIndex(remote, `\`)+1:], Remote: remote}
}

func TestR4CommaArtists(t *testing.T) {
	for _, a := range []string{"Earth, Wind & Fire", "Crosby, Stills, Nash & Young", "Emerson, Lake & Palmer", "Peter, Paul & Mary", "Tyler, the Creator"} {
		f := r4File(`a\` + a + `\Album\01 Song.flac`)
		for _, cand := range []string{
			`@@v\Music\` + a + `\Other\Song.mp3`,
			`@@v\Music\` + a + ` - Greatest Hits\Song.mp3`,
			`@@v\Music\Other\` + a + ` - Song.mp3`,
		} {
			if !SameSongBy([]string{a}, f, cand, 0) {
				t.Errorf("%q should match %q", a, cand)
			}
		}
		rel := ReleaseArtists(a + " - Album [FLAC]")
		if !SameSongBy(rel, f, `@@v\Music\`+a+`\Other\Song.mp3`, 0) {
			t.Errorf("release artists %q failed for %q", rel, a)
		}
	}
	f := r4File(`a\x\04 EARFQUAKE.flac`)
	if !SameSongBy([]string{"Tyler, the Creator"}, f, `b\Tyler, The Creator\IGOR (2019)\04 - EARFQUAKE.flac`, 0) {
		t.Error("Tyler, The Creator folder")
	}
	f = r4File(`a\Adele\Duets\01 Song.flac`)
	if !SameSongBy([]string{"Adele"}, f, `b\Adele, Sam Smith\Duets\Song.mp3`, 0) {
		t.Error("comma list must still name Adele")
	}
}

func TestR4Shelves(t *testing.T) {
	for _, g := range []string{"Hard Rock", "Heavy Metal", "Death Metal", "Black Metal", "Progressive Rock", "Prog Rock", "Soft Rock", "Rock and Roll", "Post Rock", "Metalcore", "Favorites", "Favourites", "Faves"} {
		f := r4File(`a\` + g + `\Back in Black\01 Hells Bells.flac`)
		if SameSong(f, `b\music\`+g+`\Other Album\01 Hells Bells.flac`, 0) {
			t.Errorf("%q read as artist", g)
		}
		for _, a := range artistsOf(f) {
			if a == g {
				t.Errorf("%q: artistsOf = %q", g, artistsOf(f))
			}
		}
	}
	for _, a := range []string{"Black", "Death", "Heavy", "Power", "Black Sabbath", "Death Grips", "Soft Cell", "Heavy D", "Hard-Fi", "Black Flag", "Doom"} {
		f := r4File(`a\` + a + `\Album\01 Song.flac`)
		if !SameSong(f, `b\`+a+`\Other\Song.mp3`, 0) {
			t.Errorf("%q must stay an artist", a)
		}
	}
	f := r4File(`a\Heavy Metal\Black Sabbath\Paranoid\02 Paranoid.flac`)
	if !SameSong(f, `b\Black Sabbath\Paranoid\02 - Paranoid.flac`, 0) {
		t.Error("Black Sabbath under Heavy Metal")
	}
}
