package search

import (
	"context"
	"errors"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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

// unApostrophe takes apostrophes out of a text, so "Taylor's" and "Taylors"
// say the same word.
var unApostrophe = strings.NewReplacer("'", "", "\u2019", "", "\u2018", "", "\u02bc", "", "`", "")

// tokensOf is the folded words of s in order, repeats kept: "&" is read as
// "and", apostrophes fall away, case, accents and punctuation do not count and
// digits stay ("UB40", "50 Cent").
func tokensOf(s string) []string {
	s = strings.NewReplacer("&", " and ", "+", " and ").Replace(unApostrophe.Replace(leet(s)))
	return strings.Fields(library.Normalize(library.Fold(s)))
}

// wordsOf is tokensOf with each word once, so "Simon & Garfunkel" and "Simon
// and Garfunkel" say the same words.
func wordsOf(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range tokensOf(s) {
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

// coveredBy is covered with the sets of b and of the words around already made.
func coveredBy(a []string, in, ctx map[string]bool) bool {
	for _, w := range a {
		if !in[w] && !ctx[w] {
			return false
		}
	}
	return true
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

func wordSet(list string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(list) {
		m[w] = true
	}
	return m
}

var (
	// Words that make a bracketed note name a version of the recording: other
	// mixes and edits, other languages, other takes.
	versionWord = wordSet("acapella acappella cappella capella lofi 8d vip dub reimagined redux remake vault recorded rerecorded ver explicit clean mix mixes edit edits radio club spanish espanol francais french deutsch german italian portuguese japanese chinese")
	// Words a bracketed note may carry without saying anything about the
	// recording: remasters, editions, formats, catalogue wording.
	harmlessNote = wordSet("remaster remastered deluxe edition original album bonus tracks track expanded anniversary digital standard special international super limited the a an of and cd web flac mp3 wav kbps lossless alac aac ogg m4a cbr vbr disc disk dvd lp ep single promo")
	formatNote   = wordSet("cd web flac mp3 wav kbps lossless alac aac ogg m4a cbr vbr")
	numberNote   = regexp.MustCompile(`^((19|20)\d\d|\d{2,3}(kbps|k)?|\d+(st|nd|rd|th)|v0)$`)
	versionNum   = regexp.MustCompile(`^v\d+$`)
	spacedSplit  = regexp.MustCompile(`\s+[-–—]\s+`)
	pieceSplit   = regexp.MustCompile(`\s+[-–—]\s+|[\[\](),;]`)
	// bandSplit is pieceSplit without the comma, so an artist whose name holds
	// commas ("Earth, Wind & Fire") is one unit.
	bandSplit = regexp.MustCompile(`\s+[-–—]\s+|[\[\]();]`)
)

// versionNotes are the notes of the paths that name a version, from their
// folders and file names with guests already taken out. In brackets: "(Taylor's
// Version)", "[Spanish Version]", "(Acapella)", "(Lo-Fi)", "(Live)", "(Radio
// Edit)", "(Spanish Edition)", "(v2)". Not in brackets, in a folder: a part
// that says "version" next to other words ("Album - Taylor's Version"), or a
// piano/orchestral/stripped... word together with a version, mix or edit word
// ("Album Piano Version"; the album "Piano Man" is no version). Years, formats,
// "Deluxe Edition", "Remastered", "Bonus Tracks", catalogue numbers and a bare
// "(Deluxe Version)" say nothing and are left out. Sorted, as one string, so
// two copies of a recording can be compared: a version named only in one
// copy's folder makes them different recordings.
func versionNotes(paths ...string) string {
	seen := map[string]bool{}
	for _, p := range paths {
		parts := pathParts(p)
		for i, part := range parts {
			if strings.HasPrefix(part, "@@") {
				continue
			}
			part = withoutGuests(part)
			for _, g := range tagGroup.FindAllString(part, -1) {
				if note, ok := bracketNote(wordsOf(g)); ok {
					seen[note] = true
				}
			}
			if i == len(parts)-1 {
				continue
			}
			for _, piece := range pieceSplit.Split(part, -1) {
				var rest []string
				verb, plain, mixEdit := false, false, false
				for _, w := range wordsOf(piece) {
					if harmlessNote[w] || numberNote.MatchString(w) {
						continue
					}
					rest = append(rest, w)
					verb = verb || w == "version" || w == "versions"
					plain = plain || onlyBracketed[w]
					mixEdit = mixEdit || w == "mix" || w == "mixes" || w == "edit" || w == "edits"
				}
				if toks := tokensOf(piece); len(toks) > 0 && tailWord[toks[len(toks)-1]] {
					seen["tail "+toks[len(toks)-1]] = true
				}
				if len(rest) > 1 && (verb || (plain && mixEdit)) {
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

// tailWord are words that make a folder another recording's when they end its
// name or stand alone: "Album - Dub", "Album Reimagined", "Album Latino". In
// the middle of a name they say nothing ("Piano Man").
var tailWord = wordSet("dub reimagined redux remake spanish latino espanol karaoke tribute bootleg bootlegs acapella acappella lofi vip")

func init() {
	for w := range otherRecording {
		if !onlyBracketed[w] {
			tailWord[w] = true
		}
	}
}

func hasAny(ws []string, any ...string) bool {
	for _, w := range ws {
		for _, a := range any {
			if w == a {
				return true
			}
		}
	}
	return false
}

// bracketNote is the note a bracket's words make, and whether it names a
// version at all.
func bracketNote(ws []string) (string, bool) {
	hasFormat := false
	for _, w := range ws {
		hasFormat = hasFormat || formatNote[w]
	}
	var rest []string
	for _, w := range ws {
		if !harmlessNote[w] && !numberNote.MatchString(w) {
			rest = append(rest, w)
		}
	}
	hit, edition := false, false
	for i, w := range rest {
		switch {
		case w == "version" || w == "versions":
			hit = hit || len(rest) > 1
		case versionWord[w] || otherRecording[w]:
			hit = true
		case versionNum.MatchString(w):
			hit = hit || !hasFormat
		case w == "lo" && i+1 < len(rest) && rest[i+1] == "fi":
			hit = true
		}
	}
	for _, w := range ws {
		edition = edition || w == "edition"
	}
	if edition && len(rest) > 0 {
		hit = true
	}
	return strings.Join(rest, " "), hit
}

// genericWord are words that tell nothing about whose song a file is: the
// words every share uses and the names of collections.
var genericWord = map[string]bool{}

func init() {
	for _, w := range strings.Fields("music musik musica mp3 mp3s flac lossless lossy album albums audio download downloads soulseek slsk complete share shared media library artist artists soundtrack soundtracks ost osts single singles ep compilation compilations various va new incoming hires web cd cdrip vinyl rip bit kbps khz the and of a an greatest hits best gold collection collections anthology essentials essential discography unknown misc miscellaneous unsorted other top my folder temp tmp sorted finished archive backup songs tracks track bands torrents torrent itunes spotify youtube phone usb desktop documents hires hi res classics classic rock pop jazz blues soul funk rnb hip hop hiphop rap trap metal punk indie alternative folk country classical opera electronic electronica edm dance techno house trance dnb drum bass dubstep ambient reggae ska latin world gospel disco oldies kpop jpop hits favorites favourites faves metalcore") {
		genericWord[w] = true
	}
}

// genrePhrase are compound genre and shelf names, matched whole: a band may
// share one word with them ("The Heavy", "Black Gold", "Black Sabbath").
var genrePhrase = map[string]bool{}

func init() {
	for _, g := range []string{"hard rock", "soft rock", "classic rock", "prog rock", "progressive rock", "post rock", "glam rock", "punk rock", "garage rock", "rock and roll", "rock n roll", "heavy metal", "death metal", "black metal", "thrash metal", "doom metal", "power metal", "progressive house"} {
		genrePhrase[g] = true
	}
}

var discToken = regexp.MustCompile(`^((cd|disc|disk)\d*|\d0s|(19|20)\d0s)$`)

// genericPhrase is whether words name no artist: shelves, collections, "Best
// of 2023", "Top 100 2023", "Various Artists", bare numbers.
func genericPhrase(tok []string) bool {
	if len(tok) == 1 && tok[0] == "artist" {
		return false // a band may be called that; "Artists" is the shelf
	}
	if len(tok) > 1 {
		letters := true
		for _, w := range tok {
			letters = letters && utf8.RuneCountInString(w) == 1 && strings.Trim(w, "0123456789") != ""
		}
		if letters {
			return false // "R.E.M.", "N.W.A"
		}
	}
	if len(tok) > 1 && genrePhrase[strings.Join(tok, " ")] {
		return true // "Hard Rock", "Death Metal", "Rock and Roll"
	}
	for _, w := range tok {
		if genericWord[w] || discToken.MatchString(w) || strings.Trim(w, "0123456789") == "" || utf8.RuneCountInString(w) < 2 {
			continue
		}
		return false
	}
	return true
}

// commaParts are the non-empty parts of a name cut at its commas, as words.
func commaParts(raw string) [][]string {
	var out [][]string
	for _, part := range strings.Split(raw, ",") {
		if tok := tokensOf(part); len(tok) > 0 {
			out = append(out, tok)
		}
	}
	return out
}

// genericName is genericPhrase for a name as written: also a comma list of
// generic parts ("Hard Rock, Heavy Metal", "Rock, Pop") names no artist.
func genericName(raw string) bool {
	if genericPhrase(tokensOf(raw)) {
		return true
	}
	parts := commaParts(raw)
	if len(parts) < 2 {
		return false
	}
	for _, tok := range parts {
		if !genericPhrase(tok) {
			return false
		}
	}
	return true
}

// commaGenre are genre and shelf names, matched whole, that mark a comma list
// as a shelf ("Stoner Rock, Doom", "Shoegaze, Grunge"). They count only as a
// part of a comma list: alone they may be a band ("Doom", "Jungle") and stay
// one, and a list that holds one only loses its joined key.
var commaGenre = map[string]bool{}

func init() {
	for _, g := range []string{
		// rock, punk and metal
		"shoegaze", "grunge", "post grunge", "britpop", "madchester", "dream pop", "noise pop", "jangle pop", "power pop", "pop punk", "post punk", "postpunk", "new wave", "no wave", "coldwave", "darkwave", "dark wave", "goth", "gothic", "gothic rock", "deathrock", "emo", "screamo", "hardcore", "post hardcore", "posthardcore", "grindcore", "deathcore", "mathcore", "crust", "crust punk", "powerviolence", "oi", "math rock", "noise rock", "noise", "art rock", "alt rock", "space rock", "psych", "psych rock", "psychedelic", "psychedelic rock", "psychedelia", "krautrock", "surf", "surf rock", "rockabilly", "psychobilly", "southern rock", "stoner", "stoner rock", "stoner metal", "desert rock", "sludge", "sludge metal", "doom", "drone", "nu metal", "alt metal", "groove metal", "speed metal", "thrash", "gothic metal", "symphonic metal", "folk metal", "viking metal", "industrial", "industrial metal", "djent", "post metal", "slowcore", "sadcore", "twee", "yacht rock",
		// electronic
		"idm", "synthpop", "synth pop", "electropop", "electro", "ebm", "synthwave", "retrowave", "outrun", "vaporwave", "chillwave", "chillout", "chill out", "downtempo", "trip hop", "triphop", "breakbeat", "breaks", "jungle", "garage", "uk garage", "grime", "hardstyle", "eurodance", "nu disco", "deep house", "tech house", "acid house", "minimal", "glitch", "lofi", "lo fi", "chiptune", "psytrance", "goa", "hard trance", "new age",
		// soul, jazz and the rest
		"motown", "northern soul", "neo soul", "doo wop", "swing", "big band", "bebop", "hard bop", "cool jazz", "free jazz", "acid jazz", "smooth jazz", "fusion", "jazz fusion", "bossa nova", "samba", "salsa", "cumbia", "reggaeton", "dancehall", "dub", "roots", "afrobeat", "afrobeats", "highlife", "flamenco", "fado", "chanson", "schlager", "bluegrass", "americana", "honky tonk", "alt country", "singer songwriter", "easy listening", "lounge", "exotica", "experimental", "avant garde", "avantgarde", "breakcore", "gabber", "phonk", "christmas", "xmas", "holiday", "holidays", "instrumental", "acoustic",
	} {
		commaGenre[g] = true
	}
}

// anyGenericPart is whether a comma list has a generic part on its own
// ("Indie, Shoegaze"): such a list is a shelf, not one band's name.
func anyGenericPart(raw string) bool {
	for _, tok := range commaParts(raw) {
		if genericPhrase(tok) || commaGenre[strings.Join(tok, " ")] {
			return true
		}
	}
	return false
}

var formatTail = regexp.MustCompile(`\s*[\[(]([^\])]*)[\])]\s*$`)

// ReleaseArtists are the artists a release name names, as the library builds
// the name: "Artist - Album [FLAC]", "Artist - Title [MP3]", "Folder Artist -
// File Artist - Album [FLAC]". The trailing format tag goes, the name is split
// at " - " and every part but the last (the album or title) is a candidate,
// unless it is generic ("Various Artists", "Greatest Hits", "Misc"). No
// candidate left means the artist is unknown.
func ReleaseArtists(release string) []string {
	name := strings.TrimSpace(release)
	for {
		m := formatTail.FindStringSubmatch(name)
		if m == nil {
			break
		}
		ok := false
		for _, w := range wordsOf(m[1]) {
			ok = true
			if !formatNote[w] && !numberNote.MatchString(w) && w != "lossy" && w != "ape" && w != "bit" && w != "khz" && !versionNum.MatchString(w) {
				ok = false
				break
			}
		}
		if !ok {
			break
		}
		name = strings.TrimSpace(name[:len(name)-len(m[0])])
	}
	parts := spacedSplit.Split(name, -1)
	var out []string
	seen := map[string]bool{}
	for _, p := range parts[:len(parts)-1] {
		p = strings.TrimSpace(p)
		key := strings.Join(tokensOf(p), " ")
		if genericName(p) || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// artistPhrase is an artist as words (tok) and as a key: the words with a
// leading "The" and the words "and" and "n" left out, joined without spaces,
// so "Guns N' Roses", "Guns & Roses" and "Guns and Roses", "AC/DC" and "AC-DC"
// and "ACDC", "The Beatles" and "Beatles" are the same name.
type artistPhrase struct {
	tok []string
	key string
}

var (
	// "!" and "$" between letters stand for the letter they imitate:
	// "P!nk", "Ke$ha".
	leetMid = regexp.MustCompile(`\p{L}[!$]\p{L}`)
	yearTok = regexp.MustCompile(`^(19|20)\d\d$`)
	// Words that join several artists in one name: "Adele & Foo", "Adele
	// feat. Foo", "Adele x Foo".
	listWord = wordSet("and feat featuring ft with x vs")
	// Words of a shelf folder that holds one artist's whole work.
	shelfTok = wordSet("discography discografia diskografie")
)

func leet(s string) string {
	return leetMid.ReplaceAllStringFunc(s, func(m string) string {
		r := []rune(m)
		if r[1] == '!' {
			r[1] = 'i'
		} else {
			r[1] = 's'
		}
		return string(r)
	})
}

// keyOf is the key of a name's words.
func keyOf(tok []string) string {
	if len(tok) > 1 && tok[0] == "the" {
		tok = tok[1:]
	}
	var b strings.Builder
	for _, w := range tok {
		if w != "and" && w != "n" {
			b.WriteString(w)
		}
	}
	return b.String()
}

func phrasesOf(artists []string) []artistPhrase {
	var out []artistPhrase
	for _, a := range artists {
		tok := tokensOf(leet(a))
		if genericName(a) {
			continue
		}
		if k := keyOf(tok); k != "" {
			out = append(out, artistPhrase{tok: tok, key: k})
		}
	}
	return out
}

func indexOfRun(hay, needle []string) int {
	if len(needle) == 0 {
		return -1
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		j := 0
		for j < len(needle) && hay[i+j] == needle[j] {
			j++
		}
		if j == len(needle) {
			return i
		}
	}
	return -1
}

// unitKeysOf are the keys of the units one piece of a name (the words between
// dashes and brackets) holds: the piece itself less a year at either end and
// the shelf words of a discography, and the artists it lists ("Adele & Foo",
// "Adele feat. Foo"). An artist must be a whole unit, never a part of one:
// "Adele" is no unit of "Adele Piano Collection" or "8-bit Adele".
func unitKeysOf(tok []string) []string {
	for len(tok) > 1 && yearTok.MatchString(tok[0]) {
		tok = tok[1:]
	}
	for len(tok) > 1 && yearTok.MatchString(tok[len(tok)-1]) {
		tok = tok[:len(tok)-1]
	}
	var kept []string
	shelf := false
	for _, w := range tok {
		shelf = shelf || shelfTok[w]
	}
	for _, w := range tok {
		if shelfTok[w] || (shelf && (w == "complete" || w == "full" || w == "the")) {
			continue
		}
		kept = append(kept, w)
	}
	var keys []string
	if k := keyOf(kept); k != "" {
		keys = append(keys, k)
	}
	start := 0
	for i := 0; i <= len(kept); i++ {
		if i == len(kept) || listWord[kept[i]] {
			if start > 0 || i < len(kept) {
				if k := keyOf(kept[start:i]); k != "" {
					keys = append(keys, k)
				}
			}
			start = i + 1
		}
	}
	return keys
}

// wholeKey is the key of the whole piece alone (no part of an "A & B" list), for
// names that hold commas: "Crosby, Stills, Nash & Young" is that band, never
// "Crosby, Stills & Nash".
func wholeKey(tok []string) []string {
	if keys := unitKeysOf(tok); len(keys) > 0 {
		return keys[:1]
	}
	return nil
}

// unitKeys are the keys of the units of a folder name or a whole text: each
// piece (cut at spaced dashes, brackets and commas); a piece without spaces
// is also cut at its dashes, as scene names are ("Adele-25-WEB-2015-GRP").
func unitKeys(raw string) []string {
	var keys []string
	if strings.Contains(raw, ",") {
		for _, piece := range bandSplit.Split(leet(raw), -1) {
			if strings.Contains(piece, ",") && !anyGenericPart(piece) {
				keys = append(keys, wholeKey(tokensOf(piece))...)
			}
		}
	}
	for _, piece := range pieceSplit.Split(leet(raw), -1) {
		keys = append(keys, unitKeysOf(tokensOf(piece))...)
		if !strings.ContainsAny(piece, " \t") && strings.Contains(piece, "-") {
			for _, sub := range strings.Split(piece, "-") {
				keys = append(keys, unitKeysOf(tokensOf(sub))...)
			}
		}
	}
	return keys
}

func anyKey(ph []artistPhrase, keys []string) bool {
	for _, k := range keys {
		for _, p := range ph {
			if p.key == k {
				return true
			}
		}
	}
	return false
}

// foldersName is whether a folder of the path is, or has as a unit, one of
// the artists.
func foldersName(ph []artistPhrase, remote string) bool {
	for _, part := range pathParts(remoteDir(remote)) {
		if strings.HasPrefix(part, "@@") {
			continue
		}
		if anyKey(ph, unitKeys(part)) {
			return true
		}
	}
	return false
}

// nameWithoutTitle is the file name of cand as pieces of words (cut at
// spaced dashes, scene dashes, brackets and commas) with one occurrence of
// the title taken out: what is left of the name is the artist's place. A
// self-titled song ("Bad Company - Bad Company") therefore needs its artist
// said a second time.
func nameWithoutTitle(cand string, title []string) [][]string {
	return nameWithoutTitleBy(pieceSplit, cand, title)
}

// nameWithoutTitleBy is nameWithoutTitle with the pieces cut by split.
func nameWithoutTitleBy(split *regexp.Regexp, cand string, title []string) [][]string {
	out, _ := namePieces(split, cand, title)
	return out
}

// namePieces is nameWithoutTitleBy, with the text of the split piece (as
// written, commas kept) each of its pieces lies in.
func namePieces(split *regexp.Regexp, cand string, title []string) ([][]string, []string) {
	name := leet(songName(cand))
	if len(tokensOf(trackNo.ReplaceAllString(name, ""))) > 0 {
		name = trackNo.ReplaceAllString(name, "")
	}
	name = strings.ReplaceAll(name, "_", " ")
	var flat []string
	var cut []bool  // a piece starts at this word
	var in []string // the split piece this word is in
	for _, piece := range split.Split(name, -1) {
		for i, w := range tokensOf(piece) {
			flat = append(flat, w)
			cut = append(cut, i == 0)
			in = append(in, piece)
		}
	}
	drop := make([]bool, len(flat))
	if at := indexOfRun(flat, title); at >= 0 {
		for i := range title {
			drop[at+i] = true
		}
	} else {
		for _, t := range title {
			for i, w := range flat {
				if w == t && !drop[i] {
					drop[i] = true
					break
				}
			}
		}
	}
	var out [][]string
	var from []string
	fresh := true
	for i, w := range flat {
		if drop[i] {
			fresh = true
			continue
		}
		if fresh || cut[i] {
			out = append(out, nil)
			from = append(from, in[i])
		}
		fresh = false
		out[len(out)-1] = append(out[len(out)-1], w)
	}
	return out, from
}

// titleOf are the words of f's song title: its name's words, less the
// artist's when the name says it ("Artist - Title").
func titleOf(ph []artistPhrase, f library.File) []string {
	title := tokensOf(songStem(f.Path))
	if namesArtist(songName(f.Path)) {
		for _, p := range ph {
			if at := indexOfRun(title, p.tok); at >= 0 {
				return append(append([]string{}, title[:at]...), title[at+len(p.tok):]...)
			}
		}
	}
	return title
}

// prepared is f's side of the comparison with a candidate, worked out once
// for all the candidates of a search.
type prepared struct {
	ph      []artistPhrase
	f       library.File
	want    []string
	wantSet map[string]bool
	kinds   string
	notes   string
	title   []string
	dirWord map[string]bool
}

// prepare is nil when no artist is known.
func prepare(artists []string, f library.File) *prepared {
	ph := phrasesOf(artists)
	if len(ph) == 0 {
		return nil
	}
	p := &prepared{ph: ph, f: f, want: wordsOf(songStem(f.Path)), wantSet: map[string]bool{}, dirWord: map[string]bool{}}
	for _, w := range p.want {
		p.wantSet[w] = true
	}
	for _, w := range wordsOf(remoteDir(f.Remote)) {
		p.dirWord[w] = true
	}
	p.kinds = kinds(f.Remote, f.Path)
	p.notes = versionNotes(f.Remote, f.Path)
	p.title = titleOf(ph, f)
	return p
}

// namedBy is whether cand names one of the artists: as a whole unit of one of
// its folders, or of its file name outside the title.
func (p *prepared) namedBy(cand string) bool {
	if foldersName(p.ph, cand) {
		return true
	}
	for _, piece := range nameWithoutTitle(cand, p.title) {
		if anyKey(p.ph, unitKeysOf(piece)) {
			return true
		}
	}
	if name := leet(songName(cand)); strings.Contains(name, ",") {
		// Only the artist's place counts: a comma shelf there ("Noise,
		// Drone - Song") names nobody, a comma in the title or in a bracket
		// ("Song (Club Mix, Dub)") says nothing about the artist.
		pieces, from := namePieces(bandSplit, cand, p.title)
		for i, piece := range pieces {
			if strings.Contains(from[i], ",") && anyGenericPart(from[i]) {
				continue
			}
			if anyKey(p.ph, wholeKey(piece)) {
				return true
			}
		}
	}
	return false
}

var (
	folderBracket = regexp.MustCompile(`\s*[\[(][^\])]*[\])]`)
	yearEdges     = regexp.MustCompile(`^\s*[\[(]?(19|20)\d\d[\])]?\s*[-._]*\s*|\s*[-._]*\s*[\[(]?(19|20)\d\d[\])]?\s*$`)
)

// folderArtists are the artists f's own folders say, for a caller that has
// no release name: of the folders that say something ("Music", "Downloads",
// "CD1" and the like do not) the one above the album folder, or the only one.
// A folder "Artist - Album" says its first part.
func folderArtists(f library.File) []string {
	dir := f.Remote
	if len(pathParts(remoteDir(dir))) == 0 {
		dir = f.Path
	}
	var said []string
	var both []bool
	for _, part := range pathParts(remoteDir(dir)) {
		if strings.HasPrefix(part, "@@") {
			continue
		}
		part = strings.TrimSpace(yearEdges.ReplaceAllString(folderBracket.ReplaceAllString(part, ""), ""))
		pieces := spacedSplit.Split(part, 2)
		first := strings.TrimSpace(pieces[0])
		if genericName(first) {
			continue
		}
		said = append(said, first)
		both = append(both, len(pieces) > 1)
	}
	switch n := len(said); {
	case n == 0:
		return nil
	case n == 1:
		return said[:1]
	case both[n-1]:
		return []string{said[n-2], said[n-1]}
	default:
		return said[n-2 : n-1]
	}
}

// artistsOf are the artists f names by itself: the artist of an "Artist -
// Title" file name when one of f's folders confirms it, else the artist of
// its folders.
func artistsOf(f library.File) []string {
	name := strings.TrimSpace(trackNo.ReplaceAllString(songName(f.Path), ""))
	if namesArtist(name) {
		left := name
		if loc := spacedSplit.FindStringIndex(name); loc != nil {
			left = name[:loc[0]]
		} else if i := strings.Index(name, "-"); i > 0 {
			left = strings.ReplaceAll(name[:i], "_", " ")
		}
		left = strings.TrimSpace(left)
		if ph := phrasesOf([]string{left}); len(ph) > 0 {
			dir := f.Remote
			if len(pathParts(remoteDir(dir))) == 0 {
				dir = f.Path
			}
			if foldersName(ph, dir) {
				return []string{left}
			}
		}
	}
	return folderArtists(f)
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
	// The only words "with" may be followed by in a title without naming a
	// guest: "(With You)", "(With Me)", "(With or Without You)", "(With
	// Love)". Any other word ("(with The Weeknd)", "(with No Doubt)") makes it
	// a guest credit.
	notGuest = map[string]bool{}
)

func init() {
	for _, w := range strings.Fields("official audio video music lyrics lyric visualizer hd hq flac mp3 m4a wav ogg kbps lossless cd web") {
		noiseNote[w] = true
	}
	for _, w := range strings.Fields("you me us him her them it my your our his their the a an this that or without love u ya") {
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
			rest := wordsOf(g[m[6]:m[7]])
			title := len(rest) > 0
			for _, w := range rest {
				title = title && notGuest[w]
			}
			if len(rest) == 0 || title {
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
	name := strings.NewReplacer("&", " and ", "+", " and ").Replace(unApostrophe.Replace(leet(strings.TrimSuffix(base, path.Ext(base)))))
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
	return SameSongBy(artistsOf(f), f, cand, length)
}

// SameSongBy is SameSong for a caller that knows the artist (see
// ReleaseArtists). The artist rule holds always, for a bare title and for an
// "Artist - Title" name alike: cand must name one of the artists as a whole
// phrase, in one of its folders or in its file name outside the title. With
// no artist known there is no safe other copy, and nothing is the same song.
func SameSongBy(artists []string, f library.File, cand string, length int) bool {
	p := prepare(artists, f)
	return p != nil && p.same(cand, length)
}

func (p *prepared) same(cand string, length int) bool {
	f := p.f
	if !library.Audio(remoteExt(cand)) {
		return false
	}
	if f.Length > 0 && length > 0 {
		if d := f.Length - length; d > 5 || d < -5 {
			return false
		}
	}
	have := wordsOf(songStem(cand))
	if len(p.want) == 0 || len(have) == 0 {
		return false
	}
	common := false
	for _, w := range have {
		if p.wantSet[w] {
			common = true
		}
	}
	if !common {
		return false
	}
	// A folder may say what the file names leave out: "05 Ordinary.mp3" in
	// a folder "Live at Wembley" is not the studio recording.
	if p.kinds != kinds(cand, "") {
		return false
	}
	// A version named in a bracket of either side's folders ("Fearless
	// (Taylor's Version)", "Album (Spanish Version)", "(Acapella)") or ending
	// a folder name ("Album - Dub") is named by both or the copies are
	// different recordings.
	if p.notes != versionNotes(cand) {
		return false
	}
	// A song of the same name by somebody else, a cover, or another artist's
	// album of the same name: the artist must be said.
	if !p.namedBy(cand) {
		return false
	}
	// What cand lacks must be in cand's folders; what cand adds must be in
	// f's folders.
	return covered(p.want, have, remoteDir(cand)) && coveredBy(have, p.wantSet, p.dirWord)
}

// Alternates returns other copies of the song in f: any user, any format, any
// size, best first (a free upload slot, the same format, the faster upload),
// one per user and none from a user skip names. It reuses the answers of a
// search FindFile made for f a moment ago; otherwise it runs one search, paid
// from the same budget as every other.
//
// The artist is read from f alone (see artistsOf); with none there are no
// alternates.
func (s *Searcher) Alternates(ctx context.Context, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	got, err := s.alternates(ctx, artistsOf(f), f, skip)
	if errors.Is(err, ErrNoQuery) {
		return nil, nil
	}
	return got, err
}

// ErrNoQuery is the failure of AlternatesStrict when the file names nothing
// to search for: no search ran, so "no other copy" is not known.
var ErrNoQuery = errors.New("nothing to search for: no usable artist or title")

// AlternatesStrict is AlternatesOf, except that a file with no artist or title
// to search for is ErrNoQuery instead of an empty answer.
func (s *Searcher) AlternatesStrict(ctx context.Context, release string, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	return s.alternatesOf(ctx, release, f, skip)
}

// AlternatesOf is Alternates for a file of the release called release (the
// library's name for it, "Artist - Album [FLAC]"): the artist is the one the
// name gives (see ReleaseArtists). When the name gives none ("Adele [FLAC]",
// "Rock - Album") it is the one f's own path names; with none either there
// are no alternates and no search is made.
func (s *Searcher) AlternatesOf(ctx context.Context, release string, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	got, err := s.alternatesOf(ctx, release, f, skip)
	if errors.Is(err, ErrNoQuery) {
		return nil, nil
	}
	return got, err
}

func (s *Searcher) alternatesOf(ctx context.Context, release string, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	artists := ReleaseArtists(release)
	if len(phrasesOf(artists)) == 0 {
		// "Adele [FLAC]" names no artist next to an album, and a genre folder
		// ("Rock - Album") is no artist: f's own path may still name one.
		artists = artistsOf(f)
	}
	return s.alternates(ctx, artists, f, skip)
}

func (s *Searcher) alternates(ctx context.Context, artists []string, f library.File, skip func(user string) bool) ([]library.Copy, error) {
	text := fileStem(f.Path)
	prep := prepare(artists, f)
	if text == "" || prep == nil {
		return nil, ErrNoQuery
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
			if g.Size <= 0 || !prep.same(g.Filename, g.Length) {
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
