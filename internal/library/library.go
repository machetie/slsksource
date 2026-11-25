// Package library turns Soulseek search responses into releases Ether can
// list and open: one release is one user's folder of audio files. It keeps
// the releases it has answered with, so a later /ether/files or /ether/open
// can find them again, also after a restart.
package library

import (
	"crypto/sha1"
	"encoding/base32"
	"encoding/json"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/machetie/slsksource/internal/slskd"
)

// File is one audio file of a release. Path is what Ether sees (relative,
// slash separated); Remote is the user's own name for it, which slskd needs.
type File struct {
	Path   string `json:"path"`
	Remote string `json:"remote"`
	Size   int64  `json:"size"`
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
	audioExt = map[string]bool{".flac": true, ".mp3": true, ".m4a": true, ".ogg": true, ".opus": true, ".wav": true, ".aiff": true, ".aif": true, ".ape": true, ".wv": true, ".alac": true}
	lossless = map[string]bool{".flac": true, ".wav": true, ".aiff": true, ".aif": true, ".ape": true, ".wv": true, ".alac": true}
	discDir  = regexp.MustCompile(`(?i)^(cd|disc|disk|dvd|vinyl|side)[\s._-]*[0-9a-d]{1,2}$`)
	// Folders that say nothing about what is in them.
	genericDir = regexp.MustCompile(`(?i)^(music|musik|musica|mp3|flac|lossless|albums?|audio|downloads?|complete|shared?|soulseek|slsk|my music|media|library|artists?|[a-z]|@.*|_+.*)$`)
	formatWord = regexp.MustCompile(`(?i)\b(flac|mp3|aac|m4a|ogg|opus|wav|alac|ape|lossless|320|v0)\b`)
)

func splitRemote(p string) []string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '\\' || r == '/' })
	return parts
}

// Group builds releases from search responses, best first, at most limit.
// With losslessOnly, releases without a lossless file are left out.
func Group(responses []slskd.Response, losslessOnly bool, limit int, now time.Time) []Release {
	type key struct{ user, dir string }
	byKey := map[key]*Release{}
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
			rel := name
			// "Album/Disc 2/03 Song.flac" belongs to "Album", as "Disc 2/03 Song.flac".
			if len(dirParts) >= 2 && discDir.MatchString(dirParts[len(dirParts)-1]) {
				rel = dirParts[len(dirParts)-1] + "/" + name
				dirParts = dirParts[:len(dirParts)-1]
			}
			k := key{r.Username, strings.Join(dirParts, "\\")}
			rls := byKey[k]
			if rls == nil {
				rls = &Release{User: r.Username, Dir: k.dir, At: now}
				// A fast, free uploader first; a queue or a slow line last.
				rls.score = float64(r.UploadSpeed) / 1e6
				if r.HasFreeUploadSlot {
					rls.score += 20
				}
				rls.score -= float64(r.QueueLength) * 0.5
				byKey[k] = rls
				order = append(order, k)
			}
			if rls.has(f.Filename) {
				continue // the same file answered two searches
			}
			rls.Files = append(rls.Files, File{Path: rel, Remote: f.Filename, Size: f.Size})
			rls.Size += f.Size
			if lossless[ext] {
				rls.Lossless = true
			}
			if f.BitDepth >= 24 {
				rls.score += 0.001 // only to keep a 24-bit copy ahead of an equal 16-bit one
			}
		}
	}
	out := make([]Release, 0, len(order))
	for _, k := range order {
		rls := byKey[k]
		if losslessOnly && !rls.Lossless {
			continue
		}
		sort.SliceStable(rls.Files, func(i, j int) bool { return rls.Files[i].Path < rls.Files[j].Path })
		rls.ID = releaseID(rls.User, rls.Dir)
		rls.Name = releaseName(rls)
		if rls.Lossless {
			rls.score += 30
		}
		out = append(out, *rls)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func releaseID(user, dir string) string {
	sum := sha1.Sum([]byte(user + "\x00" + dir))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))[:24]
}

// releaseName reads like a release name: "Artist - Album [FLAC]". The folder
// is the album; its parent is added when the folder does not already name it
// and the parent is not a catch-all like "music".
func releaseName(r *Release) string {
	parts := splitRemote(r.Dir)
	if len(parts) == 0 {
		return r.User
	}
	leaf := strings.TrimSpace(parts[len(parts)-1])
	name := leaf
	if len(parts) >= 2 {
		parent := strings.TrimSpace(parts[len(parts)-2])
		if parent != "" && !genericDir.MatchString(parent) && !strings.Contains(strings.ToLower(leaf), strings.ToLower(parent)) {
			name = parent + " - " + leaf
		}
	}
	if !formatWord.MatchString(name) {
		name += " [" + formatTag(r) + "]"
	}
	return name
}

func formatTag(r *Release) string {
	count := map[string]int{}
	for _, f := range r.Files {
		count[strings.ToLower(path.Ext(f.Path))]++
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
	case ".m4a":
		return "AAC"
	}
	return strings.ToUpper(strings.TrimPrefix(best, "."))
}

// Store remembers releases by id.
type Store struct {
	mu   sync.Mutex
	path string
	byID map[string]Release
	// Keep is how long an unused release is remembered.
	Keep time.Duration
}

func NewStore(statePath string) *Store {
	s := &Store{path: statePath, byID: map[string]Release{}, Keep: 14 * 24 * time.Hour}
	if b, err := os.ReadFile(statePath); err == nil {
		var list []Release
		if json.Unmarshal(b, &list) == nil {
			for _, r := range list {
				s.byID[r.ID] = r
			}
		}
	}
	return s
}

// Add remembers releases and writes the list to disk.
func (s *Store) Add(list []Release, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range list {
		s.byID[r.ID] = r
	}
	for id, r := range s.byID {
		if now.Sub(r.At) > s.Keep {
			delete(s.byID, id)
		}
	}
	all := make([]Release, 0, len(s.byID))
	for _, r := range s.byID {
		all = append(all, r)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	b, err := json.Marshal(all)
	if err != nil || s.path == "" {
		return
	}
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, s.path)
	}
}

func (s *Store) Get(id string) (Release, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byID[id]
	return r, ok
}

func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byID)
}

// Copy is one user's copy of a file.
type Copy struct {
	User string
	File File
}

// Copies lists other users' copies of f among the remembered releases: the
// same file name (letters and digits) and the same size, so the bytes are the
// same file. At most limit, newest releases first.
func (s *Store) Copies(user string, f File, limit int) []Copy {
	want := squashName(f.Path)
	s.mu.Lock()
	defer s.mu.Unlock()
	rels := make([]Release, 0, len(s.byID))
	for _, r := range s.byID {
		if r.User != user {
			rels = append(rels, r)
		}
	}
	sort.Slice(rels, func(i, j int) bool {
		if !rels[i].At.Equal(rels[j].At) {
			return rels[i].At.After(rels[j].At)
		}
		return rels[i].ID < rels[j].ID
	})
	var out []Copy
	seen := map[string]bool{}
	for _, r := range rels {
		if seen[r.User] {
			continue
		}
		for _, g := range r.Files {
			if g.Size == f.Size && squashName(g.Path) == want {
				out = append(out, Copy{User: r.User, File: g})
				seen[r.User] = true
				break
			}
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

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
