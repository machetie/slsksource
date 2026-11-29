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

func TestR4RealBandsStayArtists(t *testing.T) {
	for _, b := range []string{"The Heavy", "The Heavy Heavy", "Black Gold", "Black Country", "Black Death", "Black Rock"} {
		own := `a\Garage Rock\` + b + `\Great Vengeance\01 Short Change Hero.flac`
		rel := ReleaseArtists(b + " - Great Vengeance [FLAC]")
		if SameSongBy(rel, r4File(own), `b\Garage Rock\The Black Keys\Short Change Hero.mp3`, 0) {
			t.Errorf("%q: other band under shelf accepted", b)
		}
		if got := artistsOf(r4File(own)); len(got) != 1 || got[0] != b {
			t.Errorf("%q: artistsOf = %q", b, got)
		}
		f := r4File(`a\` + b + `\The House That Dirt Built\01 How You Like Me Now.flac`)
		if !SameSongBy(ReleaseArtists(b+" - The House That Dirt Built [FLAC]"), f, `b\`+b+`\Greatest\How You Like Me Now.mp3`, 0) {
			t.Errorf("%q: own band file refused", b)
		}
	}
	for _, g := range []string{"Garage Rock", "Punk Rock", "Classic Rock", "Doom Metal", "Glam Rock", "rock n roll", "Progressive House"} {
		f := r4File(`a\` + g + `\Back in Black\01 Hells Bells.flac`)
		if SameSong(f, `b\music\`+g+`\Other Album\01 Hells Bells.flac`, 0) {
			t.Errorf("%q read as artist", g)
		}
	}
}

func TestR4CommaRunSpansWholeGroup(t *testing.T) {
	f := r4File(`a\x\03 Wooden Ships.flac`)
	if SameSongBy([]string{"Crosby, Stills & Nash"}, f, `b\Crosby, Stills, Nash & Young\4 Way Street\Wooden Ships.mp3`, 0) {
		t.Error("CSN must not match CSNY folder")
	}
	if SameSongBy([]string{"Crosby, Stills & Nash"}, f, `b\Misc\Crosby, Stills, Nash & Young - Wooden Ships.mp3`, 0) {
		t.Error("CSN must not match CSNY file name")
	}
}

func TestR4CommaShelves(t *testing.T) {
	type c struct{ rel, own, cand string }
	for _, x := range []c{
		{"", `a\Hard Rock, Heavy Metal\AC-DC - Back in Black\01 Hells Bells.flac`, `b\Hard Rock, Heavy Metal\Whoever\Hells Bells.mp3`},
		{"Hard Rock, Heavy Metal - AC-DC - Back in Black [FLAC]", `a\x\01 Hells Bells.flac`, `b\Hard Rock, Heavy Metal\Whoever\Hells Bells.mp3`},
		{"", `a\Hard Rock, Heavy Metal\Back in Black\01 Hells Bells.flac`, `b\x\Hard Rock, Heavy Metal - Hells Bells.mp3`},
		{"", `a\Rock, Hard Rock\Album\01 Song.flac`, `b\Rock, Hard Rock\Other\Song.mp3`},
		{"", `a\Rock, Pop, Hard Rock\Album\01 Song.flac`, `b\Rock, Pop, Hard Rock\Other\Song.mp3`},
		{"", `a\Indie, Shoegaze\Loveless\01 Only Shallow.flac`, `b\Indie, Shoegaze\Other\Only Shallow.mp3`},
		{"", `a\Punk, Hardcore\Album\01 Song.flac`, `b\Punk, Hardcore\Other\Song.mp3`},
		{"", `a\Electronic, IDM\Album\01 Song.flac`, `b\Electronic, IDM\Other\Song.mp3`},
	} {
		f := r4File(x.own)
		art := ReleaseArtists(x.rel)
		if x.rel == "" || len(phrasesOf(art)) == 0 {
			art = artistsOf(f)
		}
		if SameSongBy(art, f, x.cand, 0) {
			t.Errorf("shelf accepted: %q vs %q (artists %q)", x.own, x.cand, art)
		}
	}
	for _, a := range []string{"Earth, Wind & Fire", "Crosby, Stills, Nash & Young", "Peter, Paul & Mary", "Tyler, the Creator"} {
		if genericName(a) || anyGenericPart(a) {
			t.Errorf("%q must stay an artist", a)
		}
	}
}

func TestR4CommaFileNameWholeGroup(t *testing.T) {
	f := r4File(`a\x\03 Wooden Ships.flac`)
	p := prepare([]string{"Crosby, Stills & Nash"}, f)
	for _, cand := range []string{`b\Misc\Crosby, Stills, Nash & Young - Wooden Ships.mp3`, `b\Misc\Crosby, Stills, Nash & Young - Other.mp3`} {
		if p.namedBy(cand) {
			t.Errorf("CSN named by %q", cand)
		}
	}
	p = prepare([]string{"Earth, Wind & Fire"}, r4File(`a\x\03 September.flac`))
	if !p.namedBy(`b\Misc\Earth, Wind & Fire - September.mp3`) {
		t.Error("EWF file name must name EWF")
	}
}
