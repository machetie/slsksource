package search

import (
	"strings"
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

func TestRV(t *testing.T) {
	type c struct{ want, cand string }
	for _, x := range []c{
		{`a\Adele\Album\01 Stay With Me.flac`, `b\Adele\Album\01 Stay.mp3`},
		{`a\Sam Smith\X\01 Stay With Me.flac`, `b\Sam Smith\X\01 Stay With Me.mp3`},
		{`a\Dua\X\01 Dancing With A Stranger (with Normani).flac`, `b\Sam\X\01 Dancing With A Stranger.mp3`},
		{`a\Sam Smith\X\01 Dancing With A Stranger (with Normani).flac`, `b\Sam Smith\X\01 Dancing With A Stranger (with Normani).mp3`},
		{`a\U2\X\01 With or Without You.flac`, `b\U2\X\01 With or Without You.mp3`},
		{`a\U2\X\01 With or Without You.flac`, `b\U2\X\01 Or Without You.mp3`},
		{`a\U2\X\01 With or Without You.flac`, `b\U2\X\01 You.mp3`},
		{`a\U2\X\01 With or Without You (Live).flac`, `b\U2\X\01 With or Without You (Live).mp3`},
		{`a\Z\X\01 Feat of Clay.flac`, `b\Z\X\01 Feat of Clay.mp3`},
		{`a\Z\X\01 Feat of Clay.flac`, `b\Z\X\01 Clay.mp3`},
		{`a\Z\X\01 Heart (Feat of Clay).flac`, `b\Z\X\01 Heart.mp3`},
		{`a\Z\X\01 Soft Ft Lauderdale.flac`, `b\Z\X\01 Soft.mp3`},
		{`a\Z\X\01 Title feat. Guest - Subtitle.flac`, `b\Z\X\01 Title - Subtitle.mp3`},
		{`a\Z\X\01 Title feat. Guest - Subtitle.flac`, `b\Z\X\01 Title.mp3`},
		{`a\Z\X\01 Title feat Guest.flac`, `b\Z\X\01 Title.mp3`},
		{`a\Z\X\01 Title feat Guest Remix.flac`, `b\Z\X\01 Title.mp3`},
		{`a\Z\X\01 Song - Remastered.flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (Remastered Version).flac`, `b\Z\X\01 Song (Version).mp3`},
		{`a\Z\X\01 Song (Live) (Remastered).flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (Remastered Live).flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (Live feat. Bob).flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (Live with Bob).flac`, `b\Z\X\01 Song (Live).mp3`},
		{`a\Z\X\01 Song (with Bob Remix).flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (feat. Bob) Remix.flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (Remix feat. Bob).flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (Acoustic with Bob).flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song (Remastered).flac`, `b\Z\X\01 Song (Remix).mp3`},
		{`a\Z\X\01 Song (feat. A).flac`, `b\Z\X\01 Song (feat. B).mp3`},
		{`a\Z\X\01 A (feat. B).flac`, `b\Z\X\01 B.mp3`},
		{`a\Z\X\01 Song feat. B (Live).flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song ft. B Live.flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\X\01 Song with Live.flac`, `b\Z\X\01 Song.mp3`},
		{`a\Z\Album (Remastered)\01 Song.flac`, `b\Z\Album\01 Song.mp3`},
		{`a\Z\X\01 Remastered.flac`, `b\Z\X\01 Remastered.mp3`},
		{`a\Z\X\01 Remaster.flac`, `b\Z\X\02 Other.mp3`},
		{`a\Z\X\01 (With You).flac`, `b\Z\X\01 (With Me).mp3`},
		{`a\Z\X\01 Dance (with You).flac`, `b\Z\X\01 Dance (with Me).mp3`},
		{`a\Z\X\01 Dance (with Me).flac`, `b\Z\X\01 Dance.mp3`},
		{`a\Z\X\01 Love (with Me) [Remix].flac`, `b\Z\X\01 Love.mp3`},
	} {
		f := library.File{Path: x.want[strings.LastIndex(x.want, `\`)+1:], Remote: x.want}
		t.Logf("%-62s | %-50s => %v  [%q / %q]", x.want, x.cand, SameSong(f, x.cand, 0), songStem(f.Path), songStem(x.cand))
	}
}
