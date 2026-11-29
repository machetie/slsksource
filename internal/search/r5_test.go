package search

import (
	"strings"
	"testing"
)

// r5Artists resolves the artists as AlternatesOf does: the release's, else
// the own file's.
func r5Artists(rel, own string) []string {
	art := ReleaseArtists(rel)
	if rel == "" || len(phrasesOf(art)) == 0 {
		art = artistsOf(r4File(own))
	}
	return art
}

// Comma shelves of genres outside genericWord and genrePhrase (review 3,
// finding 1): the shelf's joined key must not match the same shelf on
// another peer, in a folder or in a file name.
func TestR5CommaGenreShelves(t *testing.T) {
	shelves := []string{"Stoner Rock, Doom", "Shoegaze, Grunge", "Britpop, Grunge", "Synthwave, Darkwave", "Nu Metal, Grunge", "Hardcore, Grindcore", "Dream Pop, Shoegaze", "Shoegaze, Dream Pop",
		// review r5, finding 1: shelves of ordinary words, and more genres
		"Experimental, Noise", "Noise, Drone", "Hardcore Punk, Crust", "Lounge, Chill", "Swing, Jive", "Garage, Surf",
		"Avant Garde, Experimental", "Breakcore, Gabber", "Phonk, Drift", "Christmas, Holiday", "Instrumental, Acoustic"}
	type c struct{ rel, own, cand string }
	for _, s := range shelves {
		flat := strings.ReplaceAll(s, ",", "")
		for _, x := range []c{
			{"", `a\` + s + `\Album\01 Song.flac`, `b\` + s + `\Other\Song.mp3`},
			{"", `a\` + s + `\Back in Black\01 Hells Bells.flac`, `b\` + s + `\Whoever\Hells Bells.mp3`},
			{"", `a\` + s + `\Back in Black\01 Hells Bells.flac`, `b\x\` + s + ` - Hells Bells.mp3`},
			{"", `a\` + s + `\Back in Black\01 Hells Bells.flac`, `b\x\Hells Bells - ` + s + `.mp3`},
			{"", `a\` + s + `\AC-DC - Back in Black\01 Hells Bells.flac`, `b\` + s + `\Whoever\Hells Bells.mp3`},
			{s + " - AC-DC - Back in Black [FLAC]", `a\x\01 Hells Bells.flac`, `b\` + s + `\Whoever\Hells Bells.mp3`},
			{s + " - Back in Black [FLAC]", `a\x\01 Hells Bells.flac`, `b\` + s + `\Whoever\Hells Bells.mp3`},
			{s + " - Back in Black [FLAC]", `a\x\01 Hells Bells.flac`, `b\x\` + s + ` - Hells Bells.mp3`},
			{"", `a\Stuff\` + s + `\Back in Black\01 Hells Bells.flac`, `b\` + s + `\Lionel Richie\Hells Bells.mp3`},
			{"", `a\` + flat + `\Back in Black\01 Hells Bells.flac`, `b\` + s + `\Whoever\Hells Bells.mp3`},
			// a band folder whose name is generic ("Gold", "The Soul") leaves
			// the shelf above it as the artist
			{"", `a\` + s + `\Gold\Album\01 Song.flac`, `b\` + s + `\Whoever\Song.mp3`},
			{"", `a\` + s + `\The Soul\Album\01 Song.flac`, `b\` + s + `\Whoever\Song.mp3`},
			{"", `a\` + s + `\The Rock\Album\01 Song.flac`, `b\` + s + `\Whoever\Song.mp3`},
			// the shelf's words are no artist slot to move: the parent or the
			// album folder is not read as the artist instead
			{"", `a\Stuff\` + s + `\Back in Black\01 Hells Bells.flac`, `b\Stuff\Lionel Richie\Hells Bells.mp3`},
			{"", `a\` + s + `\Back in Black\01 Hells Bells.flac`, `b\Back in Black\Hells Bells.mp3`},
		} {
			art := r5Artists(x.rel, x.own)
			if SameSongBy(art, r4File(x.own), x.cand, 0) {
				t.Errorf("shelf accepted: rel %q own %q cand %q (artists %q)", x.rel, x.own, x.cand, art)
			}
			if p := prepare(art, r4File(x.own)); p != nil && p.namedBy(x.cand) {
				t.Errorf("shelf names the artist: rel %q own %q cand %q (artists %q)", x.rel, x.own, x.cand, art)
			}
		}
	}
}

// The comma vocabulary only takes the joined key away: a band of one genre
// word ("Doom", "Jungle") is still an artist, and the comma bands still match.
func TestR5CommaBandsStay(t *testing.T) {
	for _, a := range []string{"Doom", "Jungle", "Grunge", "Shoegaze", "Hardcore Superstar", "Stoner"} {
		f := r4File(`a\` + a + `\Album\01 Song.flac`)
		if !SameSong(f, `b\`+a+`\Other\Song.mp3`, 0) {
			t.Errorf("%q must stay an artist", a)
		}
	}
	for _, a := range []string{"Earth, Wind & Fire", "Crosby, Stills, Nash & Young", "Emerson, Lake & Palmer", "Peter, Paul & Mary", "Tyler, the Creator", "Blood, Sweat & Tears", "Brown, Bobby"} {
		f := r4File(`a\` + a + `\Album\01 Song.flac`)
		for _, art := range [][]string{ReleaseArtists(a + " - Album [FLAC]"), artistsOf(f)} {
			for _, cand := range []string{`@@v\Music\` + a + `\Other\Song.mp3`, `@@v\Music\Other\` + a + ` - Song.mp3`} {
				if !SameSongBy(art, f, cand, 0) {
					t.Errorf("%q (artists %q) should match %q", a, art, cand)
				}
			}
		}
	}
	// A title holding a comma ("Swing, Swing") leaves the comma band in the
	// file name an artist.
	// Nor does a bracket holding one (review r5, finding 3).
	for _, x := range []struct{ a, title string }{{"Earth, Wind & Fire", "Roots, Branches"}, {"Earth, Wind & Fire", "Swing, Swing"}, {"Crosby, Stills, Nash & Young", "Noise, Surf"},
		{"Earth, Wind & Fire", "Doom, Gloom"}, {"Earth, Wind & Fire", "Song (Club Mix, Dub)"}, {"Earth, Wind & Fire", "Song (Vocal, Dub)"}, {"Crosby, Stills, Nash & Young", "Ohio (Live, Electro)"}} {
		f := r4File(`a\x\01 ` + x.title + `.flac`)
		p := prepare([]string{x.a}, f)
		cand := `b\Misc\` + x.a + ` - ` + x.title + `.mp3`
		if !p.namedBy(cand) {
			t.Errorf("%q not named by %q", x.a, cand)
		}
	}
}
