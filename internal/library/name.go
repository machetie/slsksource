package library

import (
	"path"
	"regexp"
	"strings"
	"unicode"
)

var (
	// Folders that say nothing about what is in them: catch-all and sorting folders.
	genericDir = regexp.MustCompile(`(?i)^(music|musik|musica|mp3s?|flac|lossless|lossy|albums?|audio|downloads?|soulseek downloads?|complete|shared?|soulseek|slsk|my music|media|library|artists?|soundtracks?|osts?|singles?|compilations?|various( artists)?|va|new|incoming|hi-?res|24[ -]?bit|16[ -]?bit|(19|20)\d\d|[a-z]|[a-z]\s*-\s*[a-z]|@.*|_+.*)$`)
	// A letter range inside a longer folder name: "3 death metal i-z".
	rangeDir = regexp.MustCompile(`(?i)\b[a-z]-[a-z]\b`)
	// A year, or a short catalogue number in brackets, in front of an album name.
	leadYear    = regexp.MustCompile(`^[\[(]?(19|20)\d\d[\])]?\s*[-._–]*\s*`)
	leadCatalog = regexp.MustCompile(`^\[[A-Z]{2,6}[- ]?\d{2,6}\]\s*[-._–]*\s*`)
	// A track number in front of a file name: "03 ", "03. ", "01-03 - ", "(03) ".
	trackNo = regexp.MustCompile(`^\(?\d{1,3}(?:[-.]\d{1,3})?\)?(?:\s*[-._]\s*|\s+)`)
	spaces  = regexp.MustCompile(`\s+`)
)

// Normalize is text as words: lower case, letters, digits and marks kept,
// everything else a single space.
func Normalize(q string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(q) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// Words are the normalized words of s, each once.
func Words(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.Fields(Normalize(s)) {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// wordSet is a normalized text ready for hasWord.
type wordSet struct {
	text  string
	words map[string]bool
}

func newWordSet(norm string) wordSet {
	ws := wordSet{text: norm, words: map[string]bool{}}
	for _, w := range strings.Fields(norm) {
		ws.words[w] = true
	}
	return ws
}

// hasWord: w is one of the words, or, for a word with non-ASCII letters (Japanese
// text has no spaces), a part of the text.
func hasWord(ws wordSet, w string) bool {
	if ws.words[w] {
		return true
	}
	for _, r := range w {
		if r > 127 {
			return strings.Contains(ws.text, w)
		}
	}
	return false
}

func allWords(ws wordSet, words []string) bool {
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if !hasWord(ws, w) {
			return false
		}
	}
	return true
}

func anyWord(ws wordSet, words []string) bool {
	for _, w := range words {
		if hasWord(ws, w) {
			return true
		}
	}
	return false
}

func isGeneric(dir string) bool {
	d := strings.TrimSpace(dir)
	return d == "" || genericDir.MatchString(d) || rangeDir.MatchString(d)
}

// tidy makes a folder or file name readable: underscores are spaces.
func tidy(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// cleanAlbum is a folder name as an album title: no leading year or
// catalogue number, no underscores. A name that is only a year stays as it is.
func cleanAlbum(leaf string) string {
	s := strings.TrimSpace(leaf)
	for _, re := range []*regexp.Regexp{leadYear, leadCatalog} {
		if t := strings.TrimSpace(re.ReplaceAllString(s, "")); t != "" && t != s {
			s = t
		}
	}
	return tidy(s)
}

// stripTrackNo drops a track number in front of a file name (without its extension).
func stripTrackNo(base string) string {
	if t := strings.TrimSpace(trackNo.ReplaceAllString(base, "")); t != "" {
		return t
	}
	return base
}

// fileArtist splits "Artist - Title" and "NN - Artist - Title" file names.
func fileArtist(base string) (artist, title string, ok bool) {
	segs := strings.Split(stripTrackNo(base), " - ")
	if len(segs) < 2 {
		return "", "", false
	}
	a := tidy(segs[0])
	if len(a) == 0 || len(a) > 60 || !strings.ContainsFunc(a, unicode.IsLetter) || isGeneric(a) {
		return "", "", false
	}
	return a, tidy(strings.Join(segs[1:], " - ")), true
}

// commonArtist is the artist that most files name in front of their title.
// Three files or more need 60%; one or two must all agree.
func commonArtist(files []File) string {
	counts := map[string]int{}
	shown := map[string]string{}
	for _, f := range files {
		base := strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))
		if a, _, ok := fileArtist(base); ok {
			k := Normalize(a)
			counts[k]++
			if shown[k] == "" {
				shown[k] = a
			}
		}
	}
	bestK, best := "", 0
	for k, c := range counts {
		if c > best || (c == best && k < bestK) {
			bestK, best = k, c
		}
	}
	n := len(files)
	if best == 0 || (n >= 3 && best*10 < n*6) || (n < 3 && best < n) {
		return ""
	}
	return shown[bestK]
}

// pathArtist is the artist a folder path shows: the nearest of the folders
// above (at most the first limit of them, nearest first) that is not a catch-all.
// With a query, a folder that has none of its words is passed over when another
// folder or file name in the path has one: it is a genre or a shelf, not the artist.
func pathArtist(above, lower []string, limit int, qw []string) string {
	var cands []string
	for i := 0; i < limit && i < len(above); i++ {
		if c := strings.TrimSpace(above[i]); !isGeneric(c) {
			cands = append(cands, c)
		}
	}
	if len(qw) > 0 {
		hit := func(s string) bool { return anyWord(newWordSet(Normalize(s)), qw) }
		anyHit := false
		// Only the folders above are compared with each other: an album-only query
		// ("hotel california") matches the album folder and must not cost the artist
		// folder above it its place.
		_ = lower
		for _, s := range cands {
			anyHit = anyHit || hit(s)
		}
		if anyHit {
			var kept []string
			for _, c := range cands {
				if hit(c) {
					kept = append(kept, c)
				}
			}
			cands = kept
		}
	}
	if len(cands) == 0 {
		return ""
	}
	// "Artist - Discography" is the artist's shelf, not part of the name: left in, the album
	// would read as a multi-album pack.
	// "Artist - Discography (1990-2020) [FLAC]" is the artist's shelf, not part of the name:
	// left in, the album would read as a multi-album pack. A folder that is nothing but the
	// shelf word names nobody.
	for _, c := range cands {
		if a := tidy(shelfWord.ReplaceAllString(c, "")); a != "" {
			return a
		}
	}
	return ""
}

var shelfWord = regexp.MustCompile(`(?i)[\s_.-]*[\[(]?\b((the|complete|full)\s+)?(discography|discografia|diskografie|complete works)\b[\])]?(\s*[\[(][^\])]*[\])]|\s*(19|20)\d\d\s*-\s*(19|20)\d\d)*[\s_.-]*$`)

func containsNorm(whole, part string) bool {
	return strings.Contains(" "+Normalize(whole)+" ", " "+Normalize(part)+" ")
}

// nameFor reads like a release name: "Artist - Album [FLAC]". byFile is set
// when the release is one wanted file out of a folder that does not describe it.
// Evidence, best first: the artist most file names carry, then the folders above
// the album folder. With no evidence the album folder stands alone: an artist is
// never made up from the query.
func nameFor(r *Release, qw []string, byFile *File) string {
	parts := splitRemote(r.Dir)
	if len(parts) == 0 {
		return r.User
	}
	var name string
	if byFile != nil {
		name = fileName(parts, qw, *byFile)
	} else {
		name = albumName(r, parts, qw)
	}
	if !formatWord.MatchString(name) {
		name += " [" + formatTag(r) + "]"
	}
	return name
}

func albumName(r *Release, parts []string, qw []string) string {
	leaf := cleanAlbum(parts[len(parts)-1])
	if leaf == "" {
		leaf = strings.TrimSpace(parts[len(parts)-1])
	}
	hit := func(s string) bool { return len(qw) > 0 && anyWord(newWordSet(Normalize(s)), qw) }
	// What the folders above say. "Artist - Album" folders already say it; without a query
	// to check a folder above against, trust the leaf.
	leafSaysBoth := strings.Contains(leaf, " - ")
	fromPath := ""
	if !(len(qw) == 0 && leafSaysBoth) {
		above := make([]string, 0, 3)
		for i := len(parts) - 2; i >= 0; i-- {
			above = append(above, parts[i])
		}
		fromPath = pathArtist(above, []string{leaf}, 3, qw)
	}
	// What the file names say. "01 - Title - Subtitle" reads exactly like "01 - Artist -
	// Title", so a first segment that is the album itself ("One More Time - Radio Edit" in
	// the folder "One More Time") is a title, never the artist.
	fromFiles := commonArtist(r.Files)
	if fromFiles != "" && (containsNorm(leaf, fromFiles) || containsNorm(fromFiles, leaf)) {
		fromFiles = ""
	}
	artist := fromPath
	switch {
	case fromPath == "":
		if !leafSaysBoth {
			artist = fromFiles
		}
	case fromFiles != "" && len(r.Files) >= 3 && (len(qw) == 0 || (hit(fromFiles) && !hit(fromPath) && restNamesTheWork(qw, fromFiles, leaf, r.Files))):
		// The folder above is a shelf ("Misc"); three files or more name the artist asked
		// for (or, with no search text to judge by, simply agree). With a search text the
		// files' first segment is the artist only when the search has more to say than that
		// segment and the rest is found in the album folder or the titles: "hotel california"
		// alone, matching "Hotel California - Live" three times under "Eagles", is a title.
		artist = fromFiles
	}
	if artist == "" || containsNorm(leaf, artist) {
		return leaf
	}
	return artist + " - " + leaf
}

// restNamesTheWork: the search has words that first (the files' shared first segment) does
// not have, and one of them is in the album folder or in what follows first in a file name.
// Then first is who was asked for and the rest is what of theirs; otherwise first may just
// as well be a title that was searched for on its own.
func restNamesTheWork(qw []string, first, leaf string, files []File) bool {
	fw := newWordSet(Normalize(first))
	var rest []string
	for _, w := range qw {
		if !hasWord(fw, w) {
			rest = append(rest, w)
		}
	}
	if len(rest) == 0 {
		return false
	}
	if anyWord(newWordSet(Normalize(leaf)), rest) {
		return true
	}
	for _, f := range files {
		base := strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))
		if _, t, ok := fileArtist(base); ok && anyWord(newWordSet(Normalize(t)), rest) {
			return true
		}
	}
	return false
}

func fileName(parts []string, qw []string, f File) string {
	base := strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))
	title := tidy(stripTrackNo(base))
	above := make([]string, 0, 4)
	for i := len(parts) - 1; i >= 0; i-- {
		above = append(above, parts[i])
	}
	// A file name whose two halves both carry words of the query ("Cool Artist - Great
	// Track" for that search) names artist and title itself, whatever folder it lies in.
	// That holds only when no folder above is itself what was asked for: in "Eagles" a file
	// "Hotel California - Live" is a title with a subtitle, however the search was worded.
	artist := pathArtist(above, []string{title}, 4, qw)
	folderAsked := artist != "" && len(qw) > 0 && anyWord(newWordSet(Normalize(artist)), qw)
	if a, t, ok := fileArtist(base); ok && len(qw) > 0 && !folderAsked &&
		anyWord(newWordSet(Normalize(a)), qw) && anyWord(newWordSet(Normalize(t)), qw) {
		return a + " - " + t
	}
	// Otherwise the folders first; the file's own "Artist - Title" only when they show no
	// artist: "Title - Subtitle" reads the same.
	if artist != "" {
		if containsNorm(title, artist) {
			return title
		}
		return artist + " - " + title
	}
	if a, t, ok := fileArtist(base); ok {
		return a + " - " + t
	}
	return title
}
