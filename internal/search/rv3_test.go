package search

import (
	"strings"
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

func TestRV3(t *testing.T) {
	type c struct{ want, cand string }
	for _, x := range []c{
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Club Mix feat. X).mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Club Mix).mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Spanish Version feat. X).mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Dub Mix with Bob).mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Spanish Version).mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Reprise with Bob).mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Part 2 with Bob).mp3`},
		{`a\Pixies\Album\01 Song.flac`, `b\Pixies\Album\01 Song (Edit featuring Bob).mp3`},
	} {
		f := library.File{Path: x.want[strings.LastIndex(x.want, `\`)+1:], Remote: x.want}
		t.Logf("%-40s | %-50s => %v", x.want, x.cand, SameSong(f, x.cand, 0))
	}
}
