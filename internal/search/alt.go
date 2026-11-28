package search

import (
	"context"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// stemFresh is how long the answers to a search for one file's name are kept
// for Alternates, so a file whose rescue just failed costs no second search.
const stemFresh = 2 * time.Minute

type stemAnswers struct {
	res []slskd.Response
	at  time.Time
}

func (s *Searcher) keepStem(text string, res []slskd.Response) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.stems == nil {
		s.stems = map[string]stemAnswers{}
	}
	for k, v := range s.stems {
		if now.Sub(v.at) > stemFresh {
			delete(s.stems, k)
		}
	}
	s.stems[text] = stemAnswers{res: res, at: now}
}

func (s *Searcher) keptStem(text string) ([]slskd.Response, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.stems[text]
	if !ok || s.now().Sub(v.at) > stemFresh {
		return nil, false
	}
	return v.res, true
}

func remoteDir(remote string) string {
	if i := strings.LastIndexAny(remote, `/\`); i >= 0 {
		return remote[:i]
	}
	return ""
}

func remoteExt(remote string) string {
	return strings.ToLower(path.Ext(strings.ReplaceAll(remote, `\`, "/")))
}

// wordsOf is library.Words with "&" read as "and", so "Simon & Garfunkel" and
// "Simon and Garfunkel" say the same words.
func wordsOf(s string) []string {
	return library.Words(strings.ReplaceAll(s, "&", " and "))
}

// covered is whether every word of a that b lacks is said by around.
func covered(a, b []string, around string) bool {
	in := map[string]bool{}
	for _, w := range b {
		in[w] = true
	}
	ctx := map[string]bool{}
	for _, w := range wordsOf(around) {
		ctx[w] = true
	}
	for _, w := range a {
		if !in[w] && !ctx[w] {
			return false
		}
	}
	return true
}

// otherRecording are the words that make a recording another one than the
// plain song of the same name.
var otherRecording = map[string]bool{}

// onlyBracketed are the otherRecording words that are also ordinary words in
// album and artist names ("Piano Man", "Tour de France"). In a folder they
// count only inside a bracketed note ("Album (Piano Version)"); in a file
// name they always count.
var onlyBracketed = map[string]bool{}

func init() {
	for _, w := range strings.Fields("live remix remixes remixed rmx acoustic instrumental instrumentals karaoke demo demos cover covers tribute unplugged session sessions mashup nightcore slowed reverb sped extended bootleg rework stripped orchestral piano concert tour") {
		otherRecording[w] = true
	}
	for _, w := range strings.Fields("reverb extended rework stripped orchestral piano concert tour") {
		onlyBracketed[w] = true
	}
}

// pathParts splits a remote or shown path at its backslashes and slashes.
func pathParts(p string) []string {
	return strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' })
}

// kinds lists, sorted, the otherRecording words a remote path (and the
// display path, if any) says: any in the file name, and in the folders those
// that are clearly about the recording (see onlyBracketed).
func kinds(remote, shown string) string {
	seen := map[string]bool{}
	for _, p := range []string{remote, shown} {
		parts := pathParts(p)
		for i, part := range parts {
			if i == len(parts)-1 {
				for _, w := range wordsOf(part) {
					if otherRecording[w] {
						seen[w] = true
					}
				}
				continue
			}
			for _, w := range wordsOf(part) {
				if otherRecording[w] && !onlyBracketed[w] {
					seen[w] = true
				}
			}
			for _, g := range tagGroup.FindAllString(part, -1) {
				for _, w := range wordsOf(g) {
					if otherRecording[w] {
						seen[w] = true
					}
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for w := range seen {
		out = append(out, w)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

var (
	// Words that make a bracketed note name a version of the recording, besides
	// the otherRecording words and "version" itself.
	versionWord = map[string]bool{"acapella": true, "acappella": true, "cappella": true, "lofi": true, "8d": true, "vip": true}
	// Words a bracketed note may carry without saying anything about the
	// recording: remasters, editions, formats, catalogue wording.
	harmlessNote = map[string]bool{}
	numberNote   = regexp.MustCompile(`^((19|20)\d\d|\d{2,3}(kbps|k)?|v\d)$`)
)

func init() {
	for _, w := range strings.Fields("remaster remastered deluxe edition original album bonus tracks track expanded anniversary explicit digital standard special international super limited the a an of and cd web flac mp3 wav kbps lossless") {
		harmlessNote[w] = true
	}
}

// versionNotes are the bracketed notes of the paths (their folders and file
// names, guests already taken out) that name a version: "(Taylor's Version)",
// "[Spanish Version]", "(Acapella)", "(Lo-Fi)", "(Live)". Years, formats,
// "Deluxe Edition", "Remastered" and a bare "(Deluxe Version)" or "(Original
// Version)" say nothing and are left out. Sorted, as one string, so two copies
// of a recording can be compared: a version named only in one copy's album
// folder makes them different recordings.
func versionNotes(paths ...string) string {
	seen := map[string]bool{}
	for _, p := range paths {
		for _, part := range pathParts(p) {
			for _, g := range tagGroup.FindAllString(withoutGuests(part), -1) {
				var rest []string
				for _, w := range wordsOf(g) {
					if !harmlessNote[w] && !numberNote.MatchString(w) {
						rest = append(rest, w)
					}
				}
				hit := false
				for i, w := range rest {
					switch {
					case w == "version" || w == "versions":
						hit = hit || len(rest) > 1
					case versionWord[w] || otherRecording[w]:
						hit = true
					case w == "lo" && i+1 < len(rest) && rest[i+1] == "fi":
						hit = true
					}
				}
				if hit {
					seen[strings.Join(rest, " ")] = true
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return strings.Join(out, "|")
}

// compilationWord are folder words that say a folder holds many artists'
// songs, so the folders do not tell whose song a bare-titled file is.
var compilationWord = map[string]bool{"various": true, "va": true, "compilation": true, "compilations": true, "soundtrack": true, "soundtracks": true, "ost": true, "osts": true}

// underCompilation is whether any folder of the paths is a compilation's.
func underCompilation(paths ...string) bool {
	for _, p := range paths {
		parts := pathParts(p)
		for i := 0; i+1 < len(parts); i++ {
			for _, w := range wordsOf(parts[i]) {
				if compilationWord[w] {
					return true
				}
			}
		}
	}
	return false
}

// sayNothing are folder words that tell nothing about whose song a file is.
var sayNothing = map[string]bool{}

func init() {
	for _, w := range strings.Fields("music musik musica mp3 mp3s flac lossless lossy album albums audio download downloads soulseek slsk complete share shared media library artist artists soundtrack soundtracks ost single singles ep compilation compilations various va new incoming hires web cd cdrip vinyl rip bit kbps khz the and of a an") {
		sayNothing[w] = true
	}
}

// folderWords are the telling words remote's folders say that the file's own
// name (stem) does not: no numbers, formats, kinds of recording or the words
// every share uses.
func folderWords(remote string, stem []string) []string {
	in := map[string]bool{}
	for _, w := range stem {
		in[w] = true
	}
	var out []string
	for _, w := range wordsOf(strings.NewReplacer(`\`, " ", "/", " ").Replace(remoteDir(remote))) {
		if in[w] || sayNothing[w] || otherRecording[w] || len(w) < 2 || strings.ContainsAny(w, "0123456789") {
			continue
		}
		out = append(out, w)
	}
	return out
}

var (
	// A bracket, and inside one the guests it names up to its end: "(feat.
	// X)", "[with X]", "(Club Mix feat. X)". What else the bracket says
	// stays: a club mix is another recording, with or without its guests.
	tagGroup   = regexp.MustCompile(`[\[(][^\])]*[\])]`)
	tagInGroup = regexp.MustCompile(`(?i)(^|[\s_(\[])(feat|ft|featuring|with)[\s_.]+([^\])]*)`)
	// Guests named outside brackets, up to the next dash or bracket.
	tagGuests = regexp.MustCompile(`(?i)[\s_]+(feat|ft|featuring)[\s_.]+[^-()\[\]]*`)
	// "Part 2" or "Pt. II" at the end of what a guest tag swallowed: the part
	// number is the song's, not the guest's.
	tagPartEnd = regexp.MustCompile(`(?i)[\s_]+(part|pt)[\s_.]*(\d{1,2}|[ivx]{1,4})\s*$`)
	// "2011 Remaster", "Remastered 2009", "Remastered".
	tagRemaster = regexp.MustCompile(`(?i)\b((19|20)\d\d[\s_]+)?remaster(ed)?([\s_]+(19|20)\d\d)?\b`)
	// " - 2019" ending an "Artist - Song - 2019" name.
	tagYearEnd = regexp.MustCompile(`[\s_]+[-–—][\s_]*(19|20)\d\d\s*$`)
	spacedDash = regexp.MustCompile(`\S\s+[-–—]\s+\S`)
	// "Artist - Album - 01 - Song": the album and the track number are not
	// part of the song. Also "Artist - 01 - Song".
	albumTrack = regexp.MustCompile(`^(.+?)\s+[-–—]\s+.+?\s+[-–—]\s+\d{1,3}\s+[-–—]\s+(.+)$`)
	trackMid   = regexp.MustCompile(`\s+[-–—]\s+\d{1,3}\s+[-–—]\s+`)
	// Words a bracketed note may be made only of and still say nothing about
	// the recording: "(Official Audio)", "[320kbps]", "[FLAC]", "(2019)".
	noiseNote = map[string]bool{}
	// What "with" may be followed by in a title without naming a guest:
	// "(With You)", "(With Me)", "(With Love)".
	notGuest = map[string]bool{}
)

func init() {
	for _, w := range strings.Fields("official audio video music lyrics lyric visualizer hd hq explicit flac mp3 m4a wav ogg kbps lossless cd web v0 v2") {
		noiseNote[w] = true
	}
	for _, w := range strings.Fields("you me us him her them it my your our his their the a an this that everyone everybody everything someone nobody no one love or out without in on of to for all u ya") {
		notGuest[w] = true
	}
}

// onlyNoise is whether a bracket holds nothing but years, bitrates, formats
// and "official audio" style words.
func onlyNoise(g string) bool {
	ws := wordsOf(g)
	for _, w := range ws {
		if !noiseNote[w] && !numberNote.MatchString(w) {
			return false
		}
	}
	return len(ws) > 0
}

// withoutGuests takes the guests out of the brackets of name: "(feat. X)",
// "(Club Mix feat. X)" -> "(Club Mix)". A "with" opens a guest only when what
// follows is not a pronoun or a common title phrase: "(with Bob)" is a guest
// credit, "(With You)" is part of the title and stays. Unsure is kept, which
// makes the names differ and the copies refused.
func withoutGuests(name string) string {
	return tagGroup.ReplaceAllStringFunc(name, func(g string) string {
		m := tagInGroup.FindStringSubmatchIndex(g)
		if m == nil {
			return g
		}
		if strings.EqualFold(g[m[4]:m[5]], "with") {
			first := wordsOf(g[m[6]:m[7]])
			if len(first) == 0 || notGuest[first[0]] {
				return g
			}
		}
		return g[:m[0]] + g[m[2]:m[3]] + g[m[1]:]
	})
}

// songName is the file name of remote, without its extension and without the
// tags that do not make another recording: guest artists, remasters, years,
// formats, "official audio", and in "Artist - Album - 01 - Song" the album and
// the track number.
func songName(remote string) string {
	base := remote
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	name := strings.TrimSuffix(base, path.Ext(base))
	name = tagGroup.ReplaceAllStringFunc(withoutGuests(name), func(g string) string {
		if onlyNoise(g) {
			return " "
		}
		return g
	})
	name = tagGuests.ReplaceAllStringFunc(name, func(g string) string {
		if p := tagPartEnd.FindString(g); p != "" {
			return " " + strings.TrimSpace(p)
		}
		return " "
	})
	name = tagRemaster.ReplaceAllString(name, " ")
	name = strings.TrimSpace(name)
	// A year after a last dash is a tag only when an artist and a song are
	// left before it: "Prince - 1999" is a song.
	if cut := tagYearEnd.ReplaceAllString(name, ""); spacedDash.MatchString(cut) {
		name = cut
	}
	if m := albumTrack.FindStringSubmatch(name); m != nil {
		name = m[1] + " - " + m[2]
	} else {
		name = trackMid.ReplaceAllString(name, " - ")
	}
	return name
}

// songStem is fileStem of songName: the words of the name without the tags
// that do not make another recording.
func songStem(remote string) string {
	ext := path.Ext(remote)
	if i := strings.LastIndexAny(remote, `/\`); i >= 0 {
		ext = path.Ext(remote[i+1:])
	}
	// A name that was all tag ("01 Feat of Clay", "(With You)") is left alone.
	if stem := fileStem(songName(remote) + ext); strings.ContainsFunc(stem, unicode.IsLetter) {
		return stem
	}
	return fileStem(remote)
}

// namesArtist is whether a file name says more than the title: "Artist -
// Title" (a spaced dash) or the scene form "artist_name-title_words". A bare
// title leaves the artist to the folders.
func namesArtist(name string) bool {
	name = strings.TrimSpace(trackNo.ReplaceAllString(strings.TrimSpace(name), ""))
	name = strings.Trim(name, " -–—_")
	if spacedDash.MatchString(name) {
		return true
	}
	return !strings.ContainsAny(name, " \t") && strings.Contains(name, "_") && strings.Contains(name, "-")
}

// SameSong is whether the remote file cand (length in seconds, 0 unknown) is
// another copy of the song in f, whatever its format or size. The names must
// say the same words; one may leave out words the other has only when those
// are said by its own folders (an artist named in the folder and not in the
// file). A word such as "live" or "remix" that only one of them carries
// therefore makes them different songs. Lengths that are both known must
// agree within a few seconds.
func SameSong(f library.File, cand string, length int) bool {
	if !library.Audio(remoteExt(cand)) {
		return false
	}
	if f.Length > 0 && length > 0 {
		if d := f.Length - length; d > 5 || d < -5 {
			return false
		}
	}
	want, have := wordsOf(songStem(f.Path)), wordsOf(songStem(cand))
	if len(want) == 0 || len(have) == 0 {
		return false
	}
	common := false
	in := map[string]bool{}
	for _, w := range want {
		in[w] = true
	}
	for _, w := range have {
		if in[w] {
			common = true
		}
	}
	if !common {
		return false
	}
	// A folder may say what the file names leave out: "05 Ordinary.mp3" in
	// a folder "Live at Wembley" is not the studio recording.
	if kinds(f.Remote, f.Path) != kinds(cand, "") {
		return false
	}
	// A version named in a bracket of either side's folders ("Fearless
	// (Taylor's Version)", "Album (Spanish Version)", "(Acapella)") is
	// named by both or the copies are different recordings.
	if versionNotes(f.Remote, f.Path) != versionNotes(cand) {
		return false
	}
	// A file name that is a bare title (no "Artist - " in front) leaves the
	// artist to the folders.
	if !namesArtist(songName(f.Path)) {
		// Under a compilation the folders name no artist (the album's name
		// would pass for one) and there is no safe other copy to look for.
		if underCompilation(f.Remote, f.Path) {
			return false
		}
		// A song of the same name by somebody else: when f's folders name
		// anything the file names do not (the artist, the album), cand must
		// say one of those words somewhere.
		if extra := folderWords(f.Remote, want); len(extra) > 0 {
			said := map[string]bool{}
			for _, w := range wordsOf(strings.NewReplacer(`\`, " ", "/", " ").Replace(cand)) {
				said[w] = true
			}
			found := false
			for _, w := range extra {
				found = found || said[w]
			}
			if !found {
				return false
			}
		}
	}
	// What cand lacks must be in cand's folders; what cand adds must be in
	// f's folders.
	return covered(want, have, remoteDir(cand)) && covered(have, want, remoteDir(f.Remote))
}

// Alternates returns other copies of the song in f: any user, any format, any
// size, best first (a free upload slot, the same format, the faster upload),
// one per user and none from a user skip names. It reuses the answers of a
// search FindFile made for f a moment ago; otherwise it runs one search, paid
// from the same budget as every other.
func (s *Searcher) Alternates(ctx context.Context, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	text := fileStem(f.Path)
	if text == "" {
		return nil, nil
	}
	res, ok := s.keptStem(text)
	if !ok {
		d, have := s.Daemon()
		if !have {
			return nil, errNotConfigured
		}
		if err := s.notConnected(); err != nil {
			return nil, err
		}
		slots := s.take(1)
		if len(slots) == 0 {
			return nil, ErrTooManySearches
		}
		quiet := 3 * time.Second
		if s.Quiet > 0 && s.Quiet < quiet {
			quiet = s.Quiet
		}
		var err error
		res, err = d.Search(ctx, text, quiet, 100)
		s.refundIfNotStarted(slots[0], err)
		if err == nil {
			err = ctx.Err() // cut short: what came is not the whole answer
		}
		if err != nil {
			return nil, err
		}
		s.keepStem(text, res)
	}
	ext := strings.ToLower(path.Ext(f.Path))
	type cand struct {
		library.Copy
		free, same bool
		speed      int64
	}
	less := func(a, b cand) bool {
		if a.free != b.free {
			return a.free
		}
		if a.same != b.same {
			return a.same
		}
		if a.speed != b.speed {
			return a.speed > b.speed
		}
		return a.File.Remote < b.File.Remote
	}
	best := map[string]cand{}
	for _, r := range res {
		if skip != nil && skip(r.Username) {
			continue
		}
		for _, g := range r.Files {
			if g.Size <= 0 || !SameSong(f, g.Filename, g.Length) {
				continue
			}
			gext := remoteExt(g.Filename)
			c := cand{
				Copy: library.Copy{User: r.Username, File: library.File{
					Path:   strings.TrimSuffix(f.Path, path.Ext(f.Path)) + gext,
					Remote: g.Filename, Size: g.Size, Length: g.Length, BitRate: g.BitRate, BitDepth: g.BitDepth, SampleRate: g.SampleRate,
				}},
				free: r.HasFreeUploadSlot, same: gext == ext, speed: r.UploadSpeed,
			}
			if old, seen := best[r.Username]; !seen || less(c, old) {
				best[r.Username] = c
			}
		}
	}
	list := make([]cand, 0, len(best))
	for _, c := range best {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool {
		if less(list[i], list[j]) || less(list[j], list[i]) {
			return less(list[i], list[j])
		}
		return list[i].User < list[j].User
	})
	out := make([]library.Copy, 0, maxRescued)
	for _, c := range list {
		if len(out) == maxRescued {
			break
		}
		out = append(out, c.Copy)
	}
	return out, nil
}
