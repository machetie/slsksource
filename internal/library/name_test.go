package library

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/machetie/slsksource/internal/slskd"
)

var now = time.Unix(1_800_000_000, 0)

func resp(user string, files ...string) slskd.Response {
	r := slskd.Response{Username: user, HasFreeUploadSlot: true, UploadSpeed: 1_000_000}
	for _, f := range files {
		r.Files = append(r.Files, slskd.File{Filename: f, Size: 30_000_000})
	}
	return r
}

func one(t *testing.T, query string, files ...string) Release {
	t.Helper()
	got := Build([]slskd.Response{resp("u", files...)}, Options{Query: query, Now: now})
	if len(got) != 1 {
		t.Fatalf("want 1 release, got %d", len(got))
	}
	return got[0]
}

func TestJapaneseSoundtrackUnderAnArtistFolderKeepsTheArtist(t *testing.T) {
	dir := `@@abc\Music\Capcom Sound Team\モンスターハンター3 (tri-) オリジナル・サウンドトラック\`
	for _, q := range []string{"capcom sound team monster hunter 3 tri", ""} {
		r := one(t, q, dir+"01 Opening.flac", dir+"02 Village.flac")
		if want := "Capcom Sound Team - モンスターハンター3 (tri-) オリジナル・サウンドトラック [FLAC]"; r.Name != want {
			t.Errorf("query %q: %q", q, r.Name)
		}
	}
}

func TestSoundtracksFolderIsNotTheArtist(t *testing.T) {
	r := one(t, "monster hunter 3 tri", `@@abc\Music\Soundtracks\Monster Hunter Tri OST\01 Opening.flac`)
	if r.Name != "Monster Hunter Tri OST [FLAC]" {
		t.Errorf("no artist is made up: %q", r.Name)
	}
	// The files may carry the artist when the folders do not.
	r = one(t, "capcom monster hunter", `Soundtracks\Monster Hunter Tri OST\Capcom - 01 Opening.flac`, `Soundtracks\Monster Hunter Tri OST\Capcom - 02 Village.flac`)
	if r.Name != "Capcom - Monster Hunter Tri OST [FLAC]" {
		t.Errorf("artist from the file names: %q", r.Name)
	}
}

func TestSinglesFolderIsNotTheArtist(t *testing.T) {
	r := one(t, "ghost riders attack", `Music\Singles\Attack Of The Ghost Riders [2002]\01 Attack.mp3`)
	if r.Name != "Attack Of The Ghost Riders [2002] [MP3]" {
		t.Errorf("%q", r.Name)
	}
}

func TestCategoryFolderIsNotTheArtist(t *testing.T) {
	cases := []struct{ q, file, want string }{
		{"golden age eternal cosmic aeons", `3 death metal i-z\The Golden Age(mex) 2021 - Eternal Cosmic Aeons [FLAC]\01 Intro.flac`, "The Golden Age(mex) 2021 - Eternal Cosmic Aeons [FLAC]"},
		{"golden age eternal cosmic aeons", `Metal\Obscure Genre\The Golden Age\Eternal Cosmic Aeons\01 Intro.flac`, "The Golden Age - Eternal Cosmic Aeons [FLAC]"},
		{"grand theft auto vi", `Music\2026\2026 - Grand Theft Auto VI_ The Album [FLAC]\01 Song.flac`, "Grand Theft Auto VI The Album [FLAC]"},
		// A shelf nearer than the artist, found because it has none of the query's words.
		{"real artist album", `Real Artist\Rock Shelf\Album\01 Song.flac`, "Real Artist - Album [FLAC]"},
		{"real artist album", `Real Artist\New\Album\01 Song.flac`, "Real Artist - Album [FLAC]"},
	}
	for _, c := range cases {
		if r := one(t, c.q, c.file); r.Name != c.want {
			t.Errorf("%s: %q, want %q", c.file, r.Name, c.want)
		}
	}
}

func TestYearAndCataloguePrefixesAndUnderscores(t *testing.T) {
	cases := map[string]string{
		`Music\2016 - case_lang_veirs\01 Song.flac`:        "case lang veirs [FLAC]",
		`Music\(2013) - Coldplay - Atlas\01 Atlas.flac`:    "Coldplay - Atlas [FLAC]",
		`Music\Prince\1999\01 1999.flac`:                   "Prince - 1999 [FLAC]",
		`Music\[ABC-123] Some_Artist - Album\01 Song.flac`: "Some Artist - Album [FLAC]",
		`Pixies\Singles\Doolittle\01 Song.flac`:            "Pixies - Doolittle [FLAC]",
	}
	for f, want := range cases {
		if r := one(t, "", f); r.Name != want {
			t.Errorf("%s: %q, want %q", f, r.Name, want)
		}
	}
}

func TestArtistFromFileNames(t *testing.T) {
	d := `Music\Misc\Some Album\`
	r := one(t, "", d+"01 - Band Name - First.flac", d+"02 - Band Name - Second.flac", d+"03 - Band Name - Third.flac")
	if r.Name != "Misc - Band Name - Some Album [FLAC]" {
		t.Errorf("NN - Artist - Title: %q", r.Name)
	}
	r = one(t, "", d+"Band Name - First.mp3", d+"Band Name - Second.mp3", d+"Other - Third.mp3")
	if r.Name != "Misc - Band Name - Some Album [MP3]" {
		t.Errorf("most files: %q", r.Name)
	}
	r = one(t, "", d+"01 First.mp3", d+"02 Second.mp3")
	if r.Name != "Misc - Some Album [MP3]" {
		t.Errorf("no common prefix falls back to the path: %q", r.Name)
	}
}

func dump(n int, dir string, special ...string) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf(`%s\Random Song %03d.mp3`, dir, i))
	}
	return append(out, special...)
}

func TestDumpFolderOfThreeHundredFilesIsCutToTheMatchingFile(t *testing.T) {
	dir := `Share\Misc stuff`
	files := dump(300, dir, dir+`\Cool Artist - Great Track.mp3`)
	r := one(t, "cool artist great track", files...)
	found := false
	for _, f := range r.Files {
		found = found || f.Remote == dir+`\Cool Artist - Great Track.mp3`
	}
	if len(r.Files) != 40 || !found {
		t.Fatalf("the match and siblings up to 40: %d files, match kept %t", len(r.Files), found)
	}
	if r.Name != "Cool Artist - Great Track [MP3]" {
		t.Errorf("named after the file: %q", r.Name)
	}
	if r.ID == releaseID("u", dir) {
		t.Error("a cut release does not take the whole folder's id")
	}
}

func TestLooseDumpFolderKeepsOnlyTheMatchingFile(t *testing.T) {
	dir := `Share\Music`
	r := one(t, "cool artist great track", dump(300, dir, dir+`\Cool Artist - Great Track.mp3`)...)
	if len(r.Files) != 1 || r.Name != "Cool Artist - Great Track [MP3]" {
		t.Errorf("%d files, %q", len(r.Files), r.Name)
	}
}

func TestLargeAlbumFolderKeepsTheMatchAndItsSiblingsUpToForty(t *testing.T) {
	dir := `Music\Various Games\Big Collection`
	var files []string
	for i := 0; i < 300; i++ {
		files = append(files, fmt.Sprintf(`%s\%03d Song %03d.flac`, dir, i, i))
	}
	files = append(files, dir+`\150 Hero Theme.flac`, dir+`\Artist Name - Hero Theme.flac`)
	r := one(t, "artist name hero theme", files...)
	if len(r.Files) != 40 {
		t.Fatalf("matches plus siblings, capped at 40: %d", len(r.Files))
	}
	found := false
	for _, f := range r.Files {
		found = found || strings.HasSuffix(f.Remote, `Artist Name - Hero Theme.flac`)
	}
	if !found {
		t.Error("the matching file is kept")
	}
	// No file in a big folder matches: the folder is whole, to 200 files.
	r = one(t, "nothing here", dump(250, `Music\Some Artist\Everything`)...)
	if len(r.Files) != 200 || r.ID == releaseID("u", `Music\Some Artist\Everything`) {
		t.Errorf("never more than 200 files: %d", len(r.Files))
	}
}

func TestSingleMatchingFileInALooseFolderIsAOneFileRelease(t *testing.T) {
	r := one(t, "some artist some title", `Music\Singles\Some Artist - Some Title.mp3`)
	if len(r.Files) != 1 || r.Name != "Some Artist - Some Title [MP3]" {
		t.Errorf("%d files, %q", len(r.Files), r.Name)
	}
	if r.ID != releaseID("u", `Music\Singles`) {
		t.Error("nothing was cut away, the id is the folder's")
	}
	// The artist from the folder above, the title from the file.
	r = one(t, "some artist some title", `Some Artist\Music\03 Some Title.flac`, `Some Artist\Music\04 Other Thing.flac`)
	if len(r.Files) != 1 || r.Name != "Some Artist - Some Title [FLAC]" {
		t.Errorf("%d files, %q", len(r.Files), r.Name)
	}
}

func TestAFileNamedAfterTheQueryRanksAboveAFolderThatOnlyIs(t *testing.T) {
	responses := []slskd.Response{
		{Username: "folder", HasFreeUploadSlot: true, UploadSpeed: 20_000_000, Files: []slskd.File{{Filename: `Artist\Track Title\01 Intro.flac`, Size: 1000}}},
		{Username: "file", Files: []slskd.File{{Filename: `Music\Misc\Artist - Track Title.mp3`, Size: 1000}}},
		{Username: "other", HasFreeUploadSlot: true, Files: []slskd.File{{Filename: `Artist\Album\03 Track Title.flac`, Size: 1000}}},
	}
	got := Build(responses, Options{Query: "artist track title", Now: now})
	if got[2].User != "folder" {
		t.Errorf("order: %s %s %s", got[0].User, got[1].User, got[2].User)
	}
}

func TestPlausibleAudioAttributesRankAheadOfNone(t *testing.T) {
	responses := []slskd.Response{
		{Username: "bare", Files: []slskd.File{{Filename: `A\Album One\01 Song.mp3`, Size: 1000}}},
		{Username: "full", Files: []slskd.File{{Filename: `A\Album Two\01 Song.mp3`, Size: 1000, Length: 215, BitRate: 320}}},
		{Username: "odd", Files: []slskd.File{{Filename: `A\Album Three\01 Song.mp3`, Size: 1000, Length: 4, BitRate: 320}}},
	}
	got := Group(responses, false, 10, now)
	if got[0].User != "full" {
		t.Errorf("order: %s %s %s", got[0].User, got[1].User, got[2].User)
	}
	f := got[0].Files[0]
	if f.Length != 215 || f.BitRate != 320 {
		t.Errorf("attributes are carried to the stored files: %+v", f)
	}
}

func TestAnOldStateFileWithoutTheNewFieldsStillLoads(t *testing.T) {
	p := filepath.Join(t.TempDir(), "releases.json")
	old := `[{"id":"abc","name":"Old - Album [FLAC]","user":"u","dir":"Old\\Album","files":[{"path":"01 A.flac","remote":"Old\\Album\\01 A.flac","size":123}],"size":123,"lossless":true,"at":"2026-01-01T00:00:00Z"}]`
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewStore(p)
	r, ok := s.Get("abc")
	if !ok || len(r.Files) != 1 || r.Files[0].Size != 123 || r.Files[0].Length != 0 || r.Name != "Old - Album [FLAC]" {
		t.Fatalf("old release: %+v %t", r, ok)
	}
	s.Add([]Release{{ID: "n", At: time.Now(), Files: []File{{Path: "a", Remote: "a", Size: 1, Length: 200, BitRate: 320}}}}, time.Now())
	s.Flush() // the state file is written in the background; Flush writes it now
	if g, _ := NewStore(p).Get("n"); g.Files[0].Length != 200 || g.Files[0].BitRate != 320 {
		t.Errorf("new fields survive a restart: %+v", g)
	}
	if b, _ := os.ReadFile(p); strings.Contains(string(b), `"bitDepth"`) {
		t.Error("empty attributes are not written")
	}
}

func TestATitleWithASubtitleIsNotTakenForTheArtist(t *testing.T) {
	cases := []struct{ query, file, want string }{
		{"hotel california", `Music\Eagles\Hotel California\01 - Hotel California - Live.flac`, "Eagles - Hotel California [FLAC]"},
		{"hotel california", `Music\Eagles\Greatest\01 - Hotel California - Live.flac`, "Eagles - Hotel California - Greatest [FLAC]"},
		{"daft punk", `Music\Daft Punk\Homework\01 - Daftendirekt - Intro.mp3`, "Daft Punk - Homework [MP3]"},
		{"the dark side", `Music\Pink Floyd - The Dark Side of the Moon\01 - Speak to Me - Breathe.flac`, "Pink Floyd - The Dark Side of the Moon [FLAC]"},
	}
	for _, c := range cases {
		got := Build([]slskd.Response{{Username: "u", Files: []slskd.File{{Filename: c.file, Size: 30_000_000}}}}, Options{Query: c.query, Limit: 10, Now: time.Unix(1_800_000_000, 0)})
		if len(got) != 1 || got[0].Name != c.want {
			t.Errorf("%s: got %v, want %q", c.file, names(got), c.want)
		}
	}
}

func names(rs []Release) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Name)
	}
	return out
}

func TestAnArtistsDiscographyFolderIsJustTheArtist(t *testing.T) {
	got := Build([]slskd.Response{{Username: "u", Files: []slskd.File{{Filename: `Music\Daft Punk - Discography\1999 - Homework\01 - Daftendirekt.mp3`, Size: 3_000_000}}}}, Options{Query: "daft punk", Limit: 10, Now: time.Unix(1_800_000_000, 0)})
	if len(got) != 1 || got[0].Name != "Daft Punk - Homework [MP3]" {
		t.Errorf("got %v", names(got))
	}
}

func nameOf(t *testing.T, query string, paths ...string) string {
	t.Helper()
	var fs []slskd.File
	for _, p := range paths {
		fs = append(fs, slskd.File{Filename: p, Size: 30_000_000})
	}
	got := Build([]slskd.Response{{Username: "u", Files: fs}}, Options{Query: query, Limit: 10, Now: time.Unix(1_800_000_000, 0)})
	if len(got) != 1 {
		t.Fatalf("%q: %d releases %v", query, len(got), names(got))
	}
	return got[0].Name
}

func TestThreeFilesSharingATitleDoNotReplaceTheFolderArtist(t *testing.T) {
	cases := []struct {
		query, want string
		paths       []string
	}{
		{"daft punk one more time", "Daft Punk - One More Time [MP3]", []string{`Music\Daft Punk\One More Time\01 - One More Time - Radio Edit.mp3`, `Music\Daft Punk\One More Time\02 - One More Time - Extended.mp3`, `Music\Daft Punk\One More Time\03 - One More Time - Dub.mp3`}},
		{"eagles hotel california", "Eagles - Hotel California [FLAC]", []string{`Music\Eagles\Hotel California\01 - Hotel California - Live.flac`, `Music\Eagles\Hotel California\02 - Hotel California - Studio.flac`, `Music\Eagles\Hotel California\03 - Hotel California - Demo.flac`}},
		{"pink floyd wall", "Pink Floyd - The Wall [MP3]", []string{`Music\Pink Floyd\The Wall\01 - The Wall - In the Flesh.mp3`, `Music\Pink Floyd\The Wall\02 - The Wall - The Thin Ice.mp3`, `Music\Pink Floyd\The Wall\03 - The Wall - Mother.mp3`}},
		{"bach brandenburg", "Bach - Brandenburg Concertos [FLAC]", []string{`Music\Bach\Brandenburg Concertos\01 - Concerto No 1 - Allegro.flac`, `Music\Bach\Brandenburg Concertos\02 - Concerto No 1 - Adagio.flac`, `Music\Bach\Brandenburg Concertos\03 - Concerto No 1 - Menuetto.flac`}},
		{"private collection album", "Private Collection - Album [MP3]", []string{`Music\Private Collection\Album\01 x.mp3`}},
		{"daft punk homework", "Daft Punk - Homework [MP3]", []string{`Music\Daft Punk - Discography (1990-2020) [FLAC]\1997 - Homework\01 - Daftendirekt.mp3`}},
		{"daft punk homework", "Daft Punk - Homework [MP3]", []string{`Music\Daft Punk - The Discography\Homework\01 - Daftendirekt.mp3`}},
		{"daft punk homework", "Daft Punk - Homework [MP3]", []string{`Music\Daft Punk - Complete Discography [FLAC]\Homework\01 - Daftendirekt.mp3`}},
	}
	for _, c := range cases {
		if got := nameOf(t, c.query, c.paths...); got != c.want {
			t.Errorf("%s: got %q, want %q", c.paths[0], got, c.want)
		}
	}
}

func TestASubtitleWordInTheSearchDoesNotCostTheFolderArtist(t *testing.T) {
	paths := []string{`Music\Eagles\Greatest Hits\Hotel California - Live.flac`}
	for i := 0; i < 45; i++ {
		paths = append(paths, `Music\Eagles\Greatest Hits\`+string(rune('a'+i%26))+string(rune('a'+i/26))+` filler.flac`)
	}
	got := nameOf(t, "eagles hotel california live", paths...)
	if !strings.Contains(got, "Eagles") || !strings.Contains(got, "Hotel California") {
		t.Errorf("artist and title must both be in the name: %q", got)
	}
}

func TestFilesNeverReplaceAFolderArtist(t *testing.T) {
	eagles := `Music\Eagles\Greatest Hits\`
	files := func(d, first string, n int) []string {
		var out []string
		for i := 1; i <= n; i++ {
			out = append(out, fmt.Sprintf("%s%02d - %s - Part %d.flac", d, i, first, i))
		}
		return out
	}
	for _, n := range []int{3, 4, 10} {
		for q, want := range map[string]string{
			"":                               "Eagles - Hotel California - Greatest Hits [FLAC]",
			"eagles hotel california":        "Eagles - Greatest Hits [FLAC]",
			"eagles greatest hits":           "Eagles - Greatest Hits [FLAC]",
			"greatest hits":                  "Eagles - Greatest Hits [FLAC]",
			"hotel california":               "Eagles - Hotel California - Greatest Hits [FLAC]",
			"hotel california part":          "Eagles - Hotel California - Greatest Hits [FLAC]",
			"hotel california greatest hits": "Eagles - Hotel California - Greatest Hits [FLAC]",
		} {
			if r := one(t, q, files(eagles, "Hotel California", n)...); r.Name != want {
				t.Errorf("%d files, query %q: %q, want %q", n, q, r.Name, want)
			}
		}
	}
	// A shelf folder above: the artist the files name is kept next to it, whatever else is asked.
	misc := `Misc\Discovery\`
	for _, q := range []string{"daft punk", "daft punk discovery", "daft punk part"} {
		if r := one(t, q, files(misc, "Daft Punk", 5)...); r.Name != "Misc - Daft Punk - Discovery [FLAC]" {
			t.Errorf("query %q: %q", q, r.Name)
		}
	}
	// The files repeat the folder artist: said once.
	if r := one(t, "hotel california", files(`Music\Eagles\Hotel California\`, "Eagles", 4)...); r.Name != "Eagles - Hotel California [FLAC]" {
		t.Errorf("%q", r.Name)
	}
}

// Compilation folders: "Various Artists" above an album is a shelf, not an artist. The name
// is the album alone, by design: the Music plugin does not check the lead for compilations.
func TestVariousArtistsFolderIsLeftOutOfTheName(t *testing.T) {
	d := `Music\Various Artists\Now 50\`
	r := one(t, "now 50", d+"01 - Somebody - Song.flac", d+"02 - Another - Tune.flac", d+"03 - Third - Thing.flac")
	if r.Name != "Now 50 [FLAC]" {
		t.Errorf("%q", r.Name)
	}
}

func TestOneOrTwoFilesUnderAShelfFolderKeepTheArtistTheyName(t *testing.T) {
	d := `@@u\Music\Misc\Discovery\`
	a, b := d+"01 - Daft Punk - One More Time.flac", d+"02 - Daft Punk - Aerodynamic.flac"
	for _, q := range []string{"daft punk", "daft punk discovery", ""} {
		if r := one(t, q, a, b); r.Name != "Misc - Daft Punk - Discovery [FLAC]" {
			t.Errorf("two files, query %q: %q", q, r.Name)
		}
	}
	if r := one(t, "daft punk one", a); !strings.Contains(r.Name, "Daft Punk") {
		t.Errorf("one file: %q", r.Name)
	}
	e := `Music\Eagles\Greatest Hits\`
	if r := one(t, "hotel california", e+"01 - Hotel California - Live.flac", e+"02 - Hotel California - Demo.flac"); !strings.Contains(r.Name, "Eagles") {
		t.Errorf("%q", r.Name)
	}
}
