package search

import (
	"testing"

	"github.com/machetie/slsksource/internal/library"
)

// Guest artists and remaster tags do not make another recording; live and
// remix still do.
func TestSameSongIgnoresGuestAndRemasterTags(t *testing.T) {
	for _, c := range []struct {
		want, cand string
		same       bool
	}{
		{`a\Artist\Album\05 Title.flac`, `b\Artist\Album\05 Title (feat. Guest).mp3`, true},
		{`a\Artist\Album\05 Title (feat. Guest).flac`, `b\Artist\Album\05 Title.mp3`, true},
		{`a\Artist\Album\05 Title.flac`, `b\Artist\Album\05 Title (2011 Remaster).mp3`, true},
		{`a\Artist\Album\05 Title.flac`, `b\Artist\Album\05 Title - Remastered 2009.mp3`, true},
		{`a\Tame Impala\Deadbeat\04 Dracula.flac`, `b\Tame Impala\Deadbeat\04 Dracula (with JENNIE).mp3`, true},
		{`a\x\01-artist_feat._guest-title.flac`, `b\Artist\Album\01 Artist - Title.mp3`, true},
		{`a\x\Artist ft. Guest - Title.flac`, `b\y\Artist - Title.mp3`, true},
		{`a\Artist\Album\05 Title.flac`, `b\Artist\Album\05 Title (feat. Guest) (Remix).mp3`, false},
		{`a\Artist\Album\05 Title.flac`, `b\Artist\Album\05 Title (Live with the Orchestra).mp3`, false},
		{`a\Artist\Album\05 Title.flac`, `b\Artist\Album\05 Other Title (feat. Guest).mp3`, false},
		{`a\\Artist\\Album\\05 Title.flac`, `b\\Artist\\Album\\05 Title (Club Mix feat. Guest).mp3`, false},
		{`a\\Artist\\Album\\05 Title.flac`, `b\\Artist\\Album\\05 Title (Dub Mix with Bob).mp3`, false},
		{`a\\Artist\\Album\\05 Title.flac`, `b\\Artist\\Album\\05 Title (Spanish Version feat. Guest).mp3`, false},
		{`a\\Artist\\Album\\01 Feat of Clay.flac`, `b\\Artist\\Album\\01 Ft Other.mp3`, false},
		{`a\\Artist\\Album\\01 Feat of Clay.flac`, `b\\Artist\\Album\\01 Feat of Clay.mp3`, true},
		{`a\\Sam Smith\\x\\03 Stay With Me.flac`, `b\\Sam Smith\\y\\Stay With Me.mp3`, true},
		{`a\\Sam Smith\\x\\03 Stay With Me.flac`, `b\\Sam Smith\\y\\Stay.mp3`, false},
	} {
		f := library.File{Path: c.want[len(c.want)-len(base(c.want)):], Remote: c.want}
		if got := SameSong(f, c.cand, 0); got != c.same {
			t.Errorf("%s vs %s: got %v, want %v", c.want, c.cand, got, c.same)
		}
	}
}

func base(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' {
			return p[i+1:]
		}
	}
	return p
}
