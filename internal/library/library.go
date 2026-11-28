// Package library turns Soulseek search responses into releases Ether can
// list and open: one release is one user's folder of audio files. It keeps
// the releases it has answered with, so a later /ether/files or /ether/open
// can find them again, also after a restart.
package library

import (
	"crypto/sha1"
	"encoding/base32"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/machetie/slsksource/internal/slskd"
)

// File is one audio file of a release. Path is what Ether sees (relative,
// slash separated); Remote is the user's own name for it, which slskd needs.
// Length (seconds), BitRate, BitDepth and SampleRate are what the sharing
// user's client reported, 0 when it did not; they only help to rank.
type File struct {
	Path       string `json:"path"`
	Remote     string `json:"remote"`
	Size       int64  `json:"size"`
	Length     int    `json:"length,omitempty"`
	BitRate    int    `json:"bitRate,omitempty"`
	BitDepth   int    `json:"bitDepth,omitempty"`
	SampleRate int    `json:"sampleRate,omitempty"`
}

// Release is one user's folder.
type Release struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	User     string    `json:"user"`
	Dir      string    `json:"dir"`
	Files    []File    `json:"files"`
	Size     int64     `json:"size"`
	Lossless bool      `json:"lossless"`
	At       time.Time `json:"at"`

	score float64
}

func (r *Release) has(remote string) bool {
	for _, f := range r.Files {
		if f.Remote == remote {
			return true
		}
	}
	return false
}

var (
	// .m4a counts as lossy: ALAC cannot be told from AAC by name.
	audioExt = map[string]bool{".flac": true, ".mp3": true, ".m4a": true, ".aac": true, ".ogg": true, ".opus": true, ".wav": true, ".aiff": true, ".aif": true, ".ape": true, ".wv": true, ".alac": true, ".dsf": true, ".dff": true, ".tta": true, ".tak": true}
	lossless = map[string]bool{".flac": true, ".wav": true, ".aiff": true, ".aif": true, ".ape": true, ".wv": true, ".alac": true, ".dsf": true, ".dff": true, ".tta": true, ".tak": true}
	discDir  = regexp.MustCompile(`(?i)^(cd|disc|disk|dvd|vinyl|side)[\s._-]*[0-9a-d]{1,2}$`)
	// A word that names a format, and a bracketed group of nothing but such words.
	formatWord  = regexp.MustCompile(`(?i)\b(flac|mp3|aac|m4a|ogg|opus|wav|alac|ape|lossless|320|v0)\b`)
	formatGroup = regexp.MustCompile(`(?i)\s*[\[(]\s*((flac|mp3|aac|m4a|ogg|opus|wav|alac|ape|lossless|320|v0)\b[\s,/+&-]*)+[\])]\s*`)
)

const (
	// A folder with more audio files than this is cut down to the files the query is about.
	bigFolder = 40
	// The most files a release answered to Ether holds, however it came about.
	maxFiles = 200
	// The most files a release cut down to the query's files holds.
	maxTrimmed = 40
	// The most a long upload queue costs. A file named after the query earns at least 150,
	// the best unrelated release (fast, free, lossless) about 78: a long queue must never
	// sink a match below a stranger. A free lossy copy still beats a queued lossless one,
	// whose bonus is 30 against 20 for the free slot and the queue it waits in.
	maxQueuePenalty = 40.0
)

func splitRemote(p string) []string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' })
	return parts
}

// Options say what Build should do with the responses.
type Options struct {
	// Query is the search text; its words tell which files are what was asked for.
	Query string
	// LosslessOnly leaves out releases without a lossless file.
	LosslessOnly bool
	// Limit is the most releases returned (0: all).
	Limit int
	Now   time.Time
}

// Group builds releases from search responses, best first, at most limit.
// With losslessOnly, releases without a lossless file are left out.
func Group(responses []slskd.Response, losslessOnly bool, limit int, now time.Time) []Release {
	return Build(responses, Options{LosslessOnly: losslessOnly, Limit: limit, Now: now})
}

// item is one audio file while its folder is being worked out.
type item struct {
	File
	dir   string // the folder the file is in, disc folder included
	ext   string
	level int // 0 the query is not about this file, 1 its name carries what the folder lacks, 2 its name holds every query word
}

type folder struct {
	user, dir string
	speed     float64
	items     []item
}

// Build groups responses into releases, one per user folder, best first. A
// folder that is large, or loose (a "music" or "singles" folder), and has files
// whose names match the query is cut down to those files (see trim).
func Build(responses []slskd.Response, o Options) []Release {
	qw := Words(o.Query)
	// Folder names are compared without regard to case; the first spelling seen is kept.
	type key struct{ user, dir string }
	byKey := map[key]*folder{}
	var order []key
	for _, r := range responses {
		for _, f := range r.Files {
			parts := splitRemote(f.Filename)
			if len(parts) < 2 {
				continue
			}
			name := parts[len(parts)-1]
			ext := strings.ToLower(path.Ext(name))
			if !audioExt[ext] || f.Size <= 0 {
				continue
			}
			dirParts := parts[:len(parts)-1]
			full := strings.Join(dirParts, "\\")
			rel := name
			// "Album/Disc 2/03 Song.flac" belongs to "Album", as "Disc 2/03 Song.flac".
			if len(dirParts) >= 2 && discDir.MatchString(dirParts[len(dirParts)-1]) {
				rel = dirParts[len(dirParts)-1] + "/" + name
				dirParts = dirParts[:len(dirParts)-1]
			}
			spelled := strings.Join(dirParts, "\\")
			k := key{r.Username, strings.ToLower(spelled)}
			fo := byKey[k]
			if fo == nil {
				fo = &folder{user: r.Username, dir: spelled}
				// A fast, free uploader first; a queue or a slow line last.
				// Capped: a peer that reports an absurd speed must not outrank a better match.
				fo.speed = min(float64(r.UploadSpeed)/1e6, 25)
				if r.HasFreeUploadSlot {
					fo.speed += 20
				}
				fo.speed -= min(float64(max(r.QueueLength, 0))*0.5, maxQueuePenalty)
				byKey[k] = fo
				order = append(order, k)
			}
			dup := false
			for _, it := range fo.items {
				if it.Remote == f.Filename {
					dup = true // the same file answered two searches
					break
				}
			}
			if dup {
				continue
			}
			fo.items = append(fo.items, item{
				File: File{Path: rel, Remote: f.Filename, Size: f.Size, Length: f.Length, BitRate: f.BitRate, BitDepth: f.BitDepth, SampleRate: f.SampleRate},
				dir:  full, ext: ext,
			})
		}
	}
	out := make([]Release, 0, len(order))
	for _, k := range order {
		rls := finish(byKey[k], qw, o.Now)
		if o.LosslessOnly && !rls.Lossless {
			continue
		}
		out = append(out, rls)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	if o.Limit > 0 && len(out) > o.Limit {
		out = out[:o.Limit]
	}
	return out
}

// finish makes the release of one folder: marks the files the query is about,
// cuts the folder down when it is a dump, names and scores it.
func finish(fo *folder, qw []string, now time.Time) Release {
	sort.SliceStable(fo.items, func(i, j int) bool { return naturalLess(fo.items[i].Path, fo.items[j].Path) })
	dirWords := newWordSet(words(fo.dir))
	var rest []string // query words the folder path does not carry
	for _, w := range qw {
		if !hasWord(dirWords, w) {
			rest = append(rest, w)
		}
	}
	covered := len(qw) > 0 && len(rest) == 0
	matched := 0
	for i := range fo.items {
		it := &fo.items[i]
		if len(qw) == 0 {
			break
		}
		base := newWordSet(words(strings.TrimSuffix(path.Base(it.Path), it.ext)))
		switch {
		case allWords(base, qw):
			it.level = 2
		case len(rest) > 0 && allWords(base, rest):
			it.level = 1
		}
		if it.level > 0 {
			matched++
		}
	}
	items, cut := fo.items, false
	if matched > 0 && (len(items) > bigFolder || isGeneric(lastDir(fo.dir))) && len(items) > 1 {
		items, cut = trim(items, isGeneric(lastDir(fo.dir))), true
	}
	if len(items) > maxFiles {
		items, cut = items[:maxFiles], true
	}
	if len(items) == len(fo.items) {
		cut = false
	}
	rls := &Release{User: fo.user, Dir: fo.dir, At: now, score: fo.speed}
	best, plausibleFiles, specific, nLossless := 0, 0, 0, 0
	for _, it := range items {
		rls.Files = append(rls.Files, it.File)
		rls.Size += it.Size
		if lossless[it.ext] {
			nLossless++
		}
		if it.BitDepth >= 24 {
			rls.score += 0.001 // only to keep a 24-bit copy ahead of an equal 16-bit one
		}
		if plausible(it.File) {
			plausibleFiles++
		}
		best = max(best, it.level)
		if it.level > 0 {
			specific++
		}
	}
	// Lossless when most of the files are, so one bonus track does not make a folder of MP3s so.
	rls.Lossless = nLossless*2 > len(items)
	if cut {
		var names []string
		for _, f := range rls.Files {
			names = append(names, f.Remote)
		}
		rls.ID = releaseID(fo.user, fo.dir+"\x00"+strings.Join(names, "\x00"))
	} else {
		rls.ID = releaseID(fo.user, fo.dir)
	}
	// A file named after what was asked for ranks above a folder that only is; a folder that
	// carries every word itself is next.
	switch {
	case best == 2:
		rls.score += 160
	case best == 1:
		rls.score += 150
	case covered:
		rls.score += 40
	}
	// Files that report a sensible length and bit rate are real recordings, not empty shells.
	rls.score += 3 * float64(plausibleFiles) / float64(len(items))
	if rls.Lossless {
		rls.score += 30
	}
	// One file the query is about, in a folder that does not describe it (loose, or cut down
	// from a dump): the release is named after the file.
	var single *File
	if specific == 1 && (cut || isGeneric(lastDir(fo.dir))) && (len(rls.Files) == 1 || commonArtist(rls.Files) == "") {
		for i := range items {
			if items[i].level > 0 {
				single = &rls.Files[i]
			}
		}
	}
	rls.Name = nameFor(rls, qw, single)
	return *rls
}

func lastDir(dir string) string {
	parts := splitRemote(dir)
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

// trim keeps the files the query is about. In a loose folder (onlyMatches)
// the others are strangers; in a large album-like folder their siblings in the
// same folder come along, nearest to a match first, so the matcher sees the
// release around the track. At most maxTrimmed files, in path order.
func trim(items []item, onlyMatches bool) []item {
	var keep []int
	var matchIdx []int
	dirs := map[string]bool{}
	for i, it := range items {
		if it.level > 0 {
			matchIdx = append(matchIdx, i)
			dirs[it.dir] = true
		}
	}
	sort.SliceStable(matchIdx, func(a, b int) bool { return items[matchIdx[a]].level > items[matchIdx[b]].level })
	for _, i := range matchIdx {
		if len(keep) < maxTrimmed {
			keep = append(keep, i)
		}
	}
	if !onlyMatches {
		type sib struct{ idx, dist int }
		var sibs []sib
		for i, it := range items {
			if it.level > 0 || !dirs[it.dir] {
				continue
			}
			d := len(items)
			for _, m := range matchIdx {
				if x := abs(m - i); x < d {
					d = x
				}
			}
			sibs = append(sibs, sib{i, d})
		}
		sort.SliceStable(sibs, func(a, b int) bool { return sibs[a].dist < sibs[b].dist })
		for _, s := range sibs {
			if len(keep) >= maxTrimmed {
				break
			}
			keep = append(keep, s.idx)
		}
	}
	sort.Ints(keep)
	out := make([]item, 0, len(keep))
	for _, i := range keep {
		out = append(out, items[i])
	}
	return out
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// plausible: the file reports a length of a song or a long track and
// audio attributes a real file has.
func plausible(f File) bool {
	if f.Length < 15 || f.Length > 3600 {
		return false
	}
	return (f.BitRate >= 32 && f.BitRate <= 1500) || (f.SampleRate >= 8000 && f.SampleRate <= 384000) || (f.BitDepth >= 8 && f.BitDepth <= 32)
}

func releaseID(user, dir string) string {
	sum := sha1.Sum([]byte(user + "\x00" + dir))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))[:24]
}

// formatTag is the format most files have, among the lossless ones when the release
// counts as lossless and among the lossy ones when it does not, so tag and verdict agree.
func formatTag(r *Release) string {
	count := map[string]int{}
	for _, f := range r.Files {
		e := strings.ToLower(path.Ext(f.Path))
		if lossless[e] == r.Lossless {
			count[e]++
		}
	}
	if len(count) == 0 {
		for _, f := range r.Files {
			count[strings.ToLower(path.Ext(f.Path))]++
		}
	}
	best, n := "", 0
	for e, c := range count {
		if c > n || (c == n && e < best) {
			best, n = e, c
		}
	}
	switch best {
	case ".flac":
		return "FLAC"
	case ".mp3":
		return "MP3"
	case ".m4a", ".aac":
		return "AAC"
	}
	return strings.ToUpper(strings.TrimPrefix(best, "."))
}

// naturalLess orders names with digit runs as numbers, ignoring case:
// "Disc 2" before "Disc 10", "9 x" before "10 x".
func naturalLess(a, b string) bool {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	i, j := 0, 0
	for i < len(la) && j < len(lb) {
		ca, cb := la[i], lb[j]
		if isDigit(ca) && isDigit(cb) {
			si := i
			for i < len(la) && isDigit(la[i]) {
				i++
			}
			sj := j
			for j < len(lb) && isDigit(lb[j]) {
				j++
			}
			na, nb := strings.TrimLeft(la[si:i], "0"), strings.TrimLeft(lb[sj:j], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			continue
		}
		if ca != cb {
			return ca < cb
		}
		i++
		j++
	}
	if len(la)-i != len(lb)-j {
		return len(la)-i < len(lb)-j
	}
	return a < b
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func squashName(p string) string {
	base := p
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		base = p[i+1:]
	}
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Audio is whether ext (lower case, with its dot) is an audio file's.
func Audio(ext string) bool { return audioExt[ext] }
