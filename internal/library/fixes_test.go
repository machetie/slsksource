package library

import (
	"fmt"
	"strings"
	"testing"

	"github.com/machetie/slsksource/internal/slskd"
)

func sf(name string) slskd.File {
	return slskd.File{Filename: name, Size: 30_000_000, BitRate: 320, Length: 200}
}

func buildOne(t *testing.T, o Options, files ...slskd.File) Release {
	t.Helper()
	o.Now = now
	got := Build([]slskd.Response{{Username: "u", HasFreeUploadSlot: true, UploadSpeed: 1_000_000, Files: files}}, o)
	if len(got) != 1 {
		t.Fatalf("want 1 release, got %d: %+v", len(got), got)
	}
	return got[0]
}

func TestFolderSpellingsThatDifferInCaseAreOneRelease(t *testing.T) {
	got := Build([]slskd.Response{{Username: "u", Files: []slskd.File{
		sf(`Music\Pink Floyd\The Wall\01 A.flac`), sf(`music\pink floyd\the wall\02 B.flac`), sf(`Music/Pink Floyd//The Wall/03 C.flac`),
	}}}, Options{Now: now})
	if len(got) != 1 || len(got[0].Files) != 3 {
		t.Fatalf("one release of three files: %+v", got)
	}
	if got[0].Dir != `Music\Pink Floyd\The Wall` {
		t.Errorf("the first spelling is kept: %q", got[0].Dir)
	}
}

func TestOneBonusFlacDoesNotMakeAFolderOfMp3sLossless(t *testing.T) {
	var files []slskd.File
	for i := 0; i < 10; i++ {
		files = append(files, sf(fmt.Sprintf(`M\Alb\%02d Track.mp3`, i+1)))
	}
	files = append(files, sf(`M\Alb\bonus.flac`))
	r := buildOne(t, Options{}, files...)
	if r.Lossless || !strings.HasSuffix(r.Name, "[MP3]") {
		t.Errorf("a mostly-MP3 folder is lossy and says MP3: %+v", r)
	}
	if got := Build([]slskd.Response{{Username: "u", Files: files}}, Options{LosslessOnly: true, Now: now}); len(got) != 0 {
		t.Errorf("lossless only lets a folder of MP3s through: %+v", got)
	}
}

func TestHalfLosslessIsNotLosslessAndMajorityIs(t *testing.T) {
	half := buildOne(t, Options{}, sf(`M\A\1.flac`), sf(`M\A\2.mp3`))
	if half.Lossless || !strings.HasSuffix(half.Name, "[MP3]") {
		t.Errorf("a tie is not lossless, and the tag agrees: %+v", half)
	}
	most := buildOne(t, Options{}, sf(`M\A\1.flac`), sf(`M\A\2.flac`), sf(`M\A\3.mp3`))
	if !most.Lossless || !strings.HasSuffix(most.Name, "[FLAC]") {
		t.Errorf("most files lossless: %+v", most)
	}
}

func TestLosslessOnlyJudgesTheFilesLeftAfterTheCut(t *testing.T) {
	// A loose folder: the query's file is an MP3 among FLACs; the cut leaves only the MP3.
	files := []slskd.File{sf(`music\Artist - Song One.mp3`), sf(`music\Other One.flac`), sf(`music\Other Two.flac`), sf(`music\Other Three.flac`)}
	if got := Build([]slskd.Response{{Username: "u", Files: files}}, Options{Query: "artist song one", LosslessOnly: true, Now: now}); len(got) != 0 {
		t.Errorf("the cut folder holds one MP3: %+v", got)
	}
}

func TestAFolderTagThatContradictsTheFilesIsCorrected(t *testing.T) {
	cases := []struct {
		files []string
		want  string
	}{
		{[]string{`Muse\Album [FLAC]\01 A.mp3`, `Muse\Album [FLAC]\02 B.mp3`}, "Muse - Album [MP3]"},
		{[]string{`Muse\Album (MP3 320)\01 A.flac`}, "Muse - Album [FLAC]"},
		{[]string{`Muse\Album [FLAC]\01 A.flac`}, "Muse - Album [FLAC]"},
		{[]string{`Muse\Album 320\01 A.mp3`}, "Muse - Album 320"},
		{[]string{`Muse\Album 320\01 A.flac`}, "Muse - Album 320 [FLAC]"},
	}
	for _, c := range cases {
		var fs []slskd.File
		for _, f := range c.files {
			fs = append(fs, sf(f))
		}
		if r := buildOne(t, Options{}, fs...); r.Name != c.want {
			t.Errorf("%v: %q, want %q", c.files, r.Name, c.want)
		}
	}
}

func TestMoreAudioExtensionsAreKnown(t *testing.T) {
	for ext, lossless := range map[string]bool{".aac": false, ".dsf": true, ".dff": true, ".tta": true, ".tak": true, ".m4a": false} {
		r := buildOne(t, Options{}, sf(`Muse\Album\01 A`+ext))
		if r.Lossless != lossless || len(r.Files) != 1 {
			t.Errorf("%s: lossless %t, want %t (%+v)", ext, r.Lossless, lossless, r)
		}
	}
}

func TestFoldingAccentsAndFormsWhenMatching(t *testing.T) {
	cases := []struct{ query, file string }{
		{"MØ Attack of the Ghost Riders", `Music\Various Artists\Covers 2014\01 - MO - Attack of the Ghost Riders.mp3`},
		{"Björk hidden place", "Music\\Björk\\Vespertine\\01 - Hidden Place.flac"}, // query NFC, path NFD
		{"Björk hidden place", "Music\\Björk\\Vespertine\\01 - Hidden Place.flac"}, // query NFD, path NFC
		{"bjork hidden place", "Music\\Björk\\Vespertine\\01 - Hidden Place.flac"},
		{"Straße Song", `Music\Strasse\Album\01 - Song.flac`},
		{"Łódź Song", `Music\Lodz\Album\01 - Song.flac`},
		{"ギルドからの招待状", `Music\Game\02 ギルドからの招待状.flac`},
		{"Группа Песня", `Музыка\Группа - Песня.mp3`},
	}
	for _, c := range cases {
		r := buildOne(t, Options{Query: c.query}, sf(c.file))
		if r.score < 100 {
			t.Errorf("%q vs %q: score %.1f is no match", c.query, c.file, r.score)
		}
	}
	// A voiced kana is another letter: it must not match the unvoiced one.
	if r := buildOne(t, Options{Query: "がっこう"}, sf("Music\\Game\\01 かっこう.flac")); r.score >= 100 {
		t.Errorf("が matched か: score %.1f", r.score)
	}
}

func TestFoldTable(t *testing.T) {
	for in, want := range map[string]string{
		"MØ": "mo", "Björk": "bjork", "Björk": "bjork", "Straße": "strasse", "Đorđe": "dorde", "Łukasz": "lukasz",
		"Æon": "aeon", "Œuvre": "oeuvre", "Þór": "thor", "Ðe": "de", "ı": "i", "Café": "cafe",
		"ギルド": "ギルド", "が": "が", "ไทย": "ไทย", "Привет": "привет", "Йод": "йод", "한국어": "한국어", "": "",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Normalize("Beyoncé — Halo!"); got != "beyoncé halo" {
		t.Errorf("Normalize alone must not fold (the search package sends its result to slskd): %q", got)
	}
}

func TestADisplayNameKeepsItsSpelling(t *testing.T) {
	r := buildOne(t, Options{Query: "bjork"}, sf("Music\\Björk\\Vespertine\\01 - Hidden Place.flac"))
	if r.Name != "Björk - Vespertine [FLAC]" {
		t.Errorf("name: %q", r.Name)
	}
}

func TestALongQueueCostsAtMostACapAndNeverSinksAMatch(t *testing.T) {
	resp := []slskd.Response{
		{Username: "queued", QueueLength: 5000, Files: []slskd.File{sf(`M\Burna Boy\Love, Damini\01 Bigger.flac`)}},
		{Username: "stranger", HasFreeUploadSlot: true, UploadSpeed: 50_000_000, Files: []slskd.File{{Filename: `M\Other\x.flac`, Size: 5, BitRate: 900, Length: 200}}},
	}
	got := Build(resp, Options{Query: "burna boy bigger", Now: now})
	if len(got) != 2 || got[0].User != "queued" {
		t.Fatalf("a matching release behind a queue of 5000 still comes first: %+v", got)
	}
	// The queue term stops growing.
	score := func(q int) float64 {
		r := Build([]slskd.Response{{Username: "u", QueueLength: q, Files: []slskd.File{sf(`M\A\1.mp3`)}}}, Options{Now: now})
		return r[0].score
	}
	if score(100) != score(100_000) || score(0)-score(100_000) > 40.001 {
		t.Errorf("queue term: 0 -> %.1f, 100 -> %.1f, 100000 -> %.1f", score(0), score(100), score(100_000))
	}
	if score(10) <= score(60) {
		t.Errorf("a longer queue still costs: %.1f vs %.1f", score(10), score(60))
	}
}

func TestAFreeLossyCopyStillBeatsAQueuedLossless(t *testing.T) {
	for _, q := range []int{40, 100, 100_000} {
		resp := []slskd.Response{
			{Username: "queued", QueueLength: q, UploadSpeed: 1_000_000, Files: []slskd.File{{Filename: `M\Album\01 Song.flac`, Size: 5, BitDepth: 16, Length: 200}}},
			{Username: "free", HasFreeUploadSlot: true, UploadSpeed: 1_000_000, Files: []slskd.File{{Filename: `M\Album\01 Song.mp3`, Size: 5, BitRate: 320, Length: 200}}},
		}
		got := Build(resp, Options{Now: now})
		if got[0].User != "free" {
			t.Errorf("queue %d: %s first", q, got[0].User)
		}
	}
}

func TestFilesOfANewReleaseAreInNaturalOrder(t *testing.T) {
	r := buildOne(t, Options{},
		sf(`A\B\Disc 10\01 x.flac`), sf(`A\B\Disc 2\01 x.flac`), sf(`A\B\Disc 1\10 - x.flac`), sf(`A\B\Disc 1\2 - x.flac`), sf(`A\B\Disc 1\9 - Z.flac`))
	var got []string
	for _, f := range r.Files {
		got = append(got, f.Path)
	}
	want := []string{"Disc 1/2 - x.flac", "Disc 1/9 - Z.flac", "Disc 1/10 - x.flac", "Disc 2/01 x.flac", "Disc 10/01 x.flac"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("order:\n got %q\nwant %q", got, want)
	}
}

func TestNameAndGroupingSurviveHostileInput(t *testing.T) {
	names := []string{``, `\`, `\\`, `a`, `a\`, `.\.mp3`, `a\.mp3`, `[]\[].flac`, `()\() - ().flac`, ` - \ - .flac`, `a\ - .mp3`, `a\01 - .mp3`,
		`@@x\a.FLAC`, `CD1\a.mp3`, `a\CD1\CD2\a.mp3`, `a\noext`, strings.Repeat("a\\", 3000) + "b.mp3", `a\` + strings.Repeat("x", 100000) + ".mp3",
		"a\\\x00.mp3", "a\\\xff\xfe.mp3", `[FLAC]\[FLAC] - [MP3].flac`, `Discography\x - Discography - y.mp3`, `a\9999999999999999999999 - 2.mp3`,
		`ギルド\02 ギルドからの招待状.flac`, `ไทย\เพลง - ชื่อ.mp3`, `Музыка\Группа - Песня.mp3`, "Björk\\̈̈.mp3"}
	for _, q := range []string{``, ` `, `-`, `mø`, `björk`, `ギルド`, `[]`, `a`, `flac`} {
		for _, n := range names {
			for _, ls := range []bool{false, true} {
				func() {
					defer func() {
						if e := recover(); e != nil {
							t.Errorf("panic q=%q n=%.40q: %v", q, n, e)
						}
					}()
					fs := []slskd.File{sf(n), sf(n + "x.mp3"), sf(n + "y.flac")}
					for _, r := range Build([]slskd.Response{{Username: "u", Files: fs}}, Options{Query: q, LosslessOnly: ls, Limit: 3, Now: now}) {
						_ = r.Name
					}
				}()
			}
		}
	}
}

func FuzzBuild(f *testing.F) {
	f.Add("Music\\A - B\\01 - X - Y.flac", "a b", true)
	f.Add("@@x\\_\\ - .mp3", "", false)
	f.Fuzz(func(t *testing.T, name, q string, ls bool) {
		fs := []slskd.File{sf(name), sf(name + "2.mp3"), sf(name + "3.flac")}
		for _, r := range Build([]slskd.Response{{Username: "u", Files: fs}}, Options{Query: q, LosslessOnly: ls, Now: now}) {
			_ = r.Name
		}
		_ = Fold(name)
	})
}
