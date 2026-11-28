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

// covered is whether every word of a that b lacks is said by around.
func covered(a, b []string, around string) bool {
	in := map[string]bool{}
	for _, w := range b {
		in[w] = true
	}
	ctx := map[string]bool{}
	for _, w := range library.Words(around) {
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

func init() {
	for _, w := range strings.Fields("live remix remixes remixed rmx acoustic instrumental instrumentals karaoke demo demos cover covers tribute unplugged session sessions mashup nightcore slowed reverb sped extended bootleg rework stripped orchestral piano concert tour") {
		otherRecording[w] = true
	}
}

// kinds lists, sorted, the otherRecording words a remote path (and the
// display path, if any) says anywhere: in the file name or in a folder.
func kinds(remote, shown string) string {
	seen := map[string]bool{}
	for _, w := range library.Words(strings.NewReplacer(`\`, " ", "/", " ").Replace(remote) + " " + shown) {
		if otherRecording[w] {
			seen[w] = true
		}
	}
	out := make([]string, 0, len(seen))
	for w := range seen {
		out = append(out, w)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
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
	for _, w := range library.Words(strings.NewReplacer(`\`, " ", "/", " ").Replace(remoteDir(remote))) {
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
	tagInGroup = regexp.MustCompile(`(?i)(^|[\s_(\[])(feat|ft|featuring|with)[\s_.]+[^\])]*`)
	// Guests named outside brackets, up to the next dash or bracket.
	tagGuests = regexp.MustCompile(`(?i)[\s_]+(feat|ft|featuring)[\s_.]+[^-()\[\]]*`)
	// "2011 Remaster", "Remastered 2009", "Remastered".
	tagRemaster = regexp.MustCompile(`(?i)\b((19|20)\d\d[\s_]+)?remaster(ed)?([\s_]+(19|20)\d\d)?\b`)
)

// songStem is fileStem without the tags that do not make another recording:
// guest artists and remasters.
func songStem(remote string) string {
	base := remote
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	ext := path.Ext(base)
	name := strings.TrimSuffix(base, ext)
	name = tagGroup.ReplaceAllStringFunc(name, func(g string) string {
		return tagInGroup.ReplaceAllString(g, "$1")
	})
	name = tagGuests.ReplaceAllString(name, " ")
	name = tagRemaster.ReplaceAllString(name, " ")
	// A name that was all tag ("01 Feat of Clay", "(With You)") is left alone.
	if stem := fileStem(name + ext); strings.ContainsFunc(stem, unicode.IsLetter) {
		return stem
	}
	return fileStem(remote)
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
	want, have := library.Words(songStem(f.Path)), library.Words(songStem(cand))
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
	// A song of the same name by somebody else: when f's folders name
	// anything the file names do not (the artist, the album), cand must say
	// one of those words somewhere. Only for a name that is a bare title
	// (a word or two): a longer one names its artist itself, and its folder
	// may be a compilation's, which says nothing of the artist.
	if extra := folderWords(f.Remote, want); len(want) <= 2 && len(extra) > 0 {
		said := map[string]bool{}
		for _, w := range library.Words(strings.NewReplacer(`\`, " ", "/", " ").Replace(cand)) {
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
