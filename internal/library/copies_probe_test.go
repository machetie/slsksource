package library

import (
	"testing"
	"time"
)

// Two different songs with the same generic name and size, both lengths known
// and different: Copies must not offer one as another copy of the other.
func TestCopiesAcrossArtists(t *testing.T) {
	s := NewStore("")
	now := time.Now()
	a := File{Path: "01 Intro.mp3", Remote: `@@a\Music\Artist A\Album A\01 Intro.mp3`, Size: 3_840_000, Length: 240}
	b := File{Path: "01 Intro.mp3", Remote: `@@b\Music\Artist B\Other Album\01 Intro.mp3`, Size: 3_840_000, Length: 300}
	s.Add([]Release{
		{ID: "ra", User: "alice", Name: "Artist A - Album A", Dir: "Album A", Files: []File{a}, At: now},
		{ID: "rb", User: "bob", Name: "Artist B - Other Album", Dir: "Other Album", Files: []File{b}, At: now},
	}, now)
	got := s.Copies("alice", a, 3)
	if len(got) != 0 {
		t.Fatalf("alice's %q has %d 'copies' from other artists: %+v", a.Remote, len(got), got)
	}
}

// Only two known lengths that differ by more than 2 s reject a copy; a missing
// length on either side keeps the name and size rule, whatever the folder.
func TestCopiesKeepsRealAlternates(t *testing.T) {
	now := time.Now()
	a := File{Path: "01 Intro.mp3", Remote: `@@a\Music\Artist A\Album A\01 Intro.mp3`, Size: 3_840_000, Length: 240}
	cases := []struct {
		name string
		a    File
		b    File
		want int
	}{
		{"same folder, length unknown", a, File{Path: "01 Intro.mp3", Remote: `@@b\x\Album A\01 Intro.mp3`, Size: 3_840_000}, 1},
		{"other folder, other side length unknown", a, File{Path: "01 Intro.mp3", Remote: `@@b\x\Other\01 Intro.mp3`, Size: 3_840_000}, 1},
		{"other folder, this side length unknown", File{Path: "01 Intro.mp3", Remote: a.Remote, Size: 3_840_000}, File{Path: "01 Intro.mp3", Remote: `@@b\x\Other\01 Intro.mp3`, Size: 3_840_000, Length: 300}, 1},
		{"other folder, same length", a, File{Path: "01 Intro.mp3", Remote: `@@b\x\Album A (2012)\01 Intro.mp3`, Size: 3_840_000, Length: 241}, 1},
		{"both lengths known and far apart", a, File{Path: "01 Intro.mp3", Remote: `@@b\x\Album A\01 Intro.mp3`, Size: 3_840_000, Length: 300}, 0},
	}
	for _, c := range cases {
		s := NewStore("")
		s.Add([]Release{
			{ID: "ra", User: "alice", Name: "A", Dir: "Album A", Files: []File{c.a}, At: now},
			{ID: "rb", User: "bob", Name: "B", Dir: "x", Files: []File{c.b}, At: now},
		}, now)
		if got := s.Copies("alice", c.a, 3); len(got) != c.want {
			t.Errorf("%s: %d copies, want %d: %+v", c.name, len(got), c.want, got)
		}
	}
}
