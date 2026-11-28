package search

import (
	"strings"
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

func TestRV2(t *testing.T) {
	type c struct{ want, cand string }
	for _, x := range []c{
		{`a\Pixies\Album (Remastered)\01 Song.flac`, `b\Pixies\Album\01 Song.mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album (Remastered)\01 Song.mp3`},
		{`a\Pixies\Album (2011 Remaster)\01 Song.flac`, `b\Pixies\Album\01 Song.mp3`},
		{`a\Pixies\Album (Remastered)\01 Song Of Love Today.flac`, `b\Pixies\Album\01 Song Of Love Today.mp3`},
		{`a\Pixies\Album\01 Feat of Clay.flac`, `b\Pixies\Album\01 Feat Something Else.mp3`},
		{`a\Pixies\Album\01 Feat of Clay.flac`, `b\Pixies\Album\01 Ft Other.mp3`},
		{`a\Pixies\Album\01 Pixies - Feat of Clay.flac`, `b\Pixies\Album\01 Pixies - Other Song.mp3`},
		{`a\Pixies\Album\Pixies - Feat of Clay.flac`, `b\Pixies\Album\Pixies.mp3`},
		{`a\Pixies\Album\01 Song (Remastered 2011).flac`, `b\Pixies\Album\01 Song.mp3`},
		{`a\Pixies\Album\01 Song 2011 Remaster.flac`, `b\Pixies\Album\01 Song.mp3`},
		{`a\Blur\Album\02 Song 2.flac`, `b\Blur\Album\02 Song.mp3`},
		{`a\Blur\Album\02 Song 2 (2012 Remaster).flac`, `b\Blur\Album\02 Song 2.mp3`},
		{`a\Blur\Album\02 Song 2 2012 Remaster.flac`, `b\Blur\Album\02 Song.mp3`},
		{`a\Blur\Album\02 Heroes (Remaster 2017).flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes [Remastered 2017].flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Live) [Remastered].flac`, `b\Blur\Album\02 Heroes (Live).mp3`},
		{`a\Blur\Album\02 Heroes (Live) [Remastered].flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Live at Wembley with Bob).flac`, `b\Blur\Album\02 Heroes (Live at Wembley).mp3`},
		{`a\Blur\Album\02 Heroes (Live at Wembley with Bob).flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Radio Edit feat. X).flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Original Mix) (with X).flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Part with Me).flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Reprise with strings).flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Instrumental with Choir).flac`, `b\Blur\Album\02 Heroes.mp3`},
		{`a\Blur\Album\02 Heroes (Radio Edit).flac`, `b\Blur\Album\02 Heroes.mp3`},
	} {
		f := library.File{Path: x.want[strings.LastIndex(x.want, `\`)+1:], Remote: x.want}
		t.Logf("%-62s | %-50s => %v  [%q / %q]", x.want, x.cand, SameSong(f, x.cand, 0), songStem(f.Path), songStem(x.cand))
	}
}
