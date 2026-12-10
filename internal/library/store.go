package library

import (
	"encoding/json"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMaxEntries is how many releases a Store remembers.
	DefaultMaxEntries = 5000
	// writeGap is the least time between two writes of the state file.
	writeGap = 2 * time.Second
	// maxStoredFiles is the most files a stored release grows to by merging later answers.
	maxStoredFiles = 4 * maxFiles
)

// entry is a remembered release; used orders the entries by last use.
type entry struct {
	rel  Release
	used uint64
}

// Store remembers releases by id. A stored release's files keep their indexes
// for as long as it is remembered: Ether lists them and opens them by index.
//
// The state file is written in the background, at most once per couple of
// seconds, never while the lock that Get needs is held; Flush writes it now.
type Store struct {
	mu     sync.Mutex
	path   string
	byID   map[string]*entry
	seq    uint64
	dirty  bool
	timer  bool // a background write is scheduled or running
	last   time.Time
	writes int        // state file writes so far
	wmu    sync.Mutex // one writer at a time

	// Keep is how long an unused release is remembered.
	Keep time.Duration
	// Max is the most releases remembered; the least recently used go first.
	Max int
	// Now is the clock that stamps a release when it is read; time.Now unless a test sets it.
	Now func() time.Time
}

// NewStore reads the state file at statePath (none when empty) and keeps it up to date.
func NewStore(statePath string) *Store {
	s := &Store{path: statePath, byID: map[string]*entry{}, Keep: 14 * 24 * time.Hour, Max: DefaultMaxEntries, Now: time.Now}
	if b, err := os.ReadFile(statePath); err == nil {
		var list []Release
		if err := json.Unmarshal(b, &list); err != nil {
			// Keep the bad file: the next write would overwrite it.
			kept := statePath + ".corrupt-" + time.Now().Format("20060102-150405")
			if rerr := os.Rename(statePath, kept); rerr != nil {
				log.Printf("slsksource: ERROR: the release state file %s is not valid JSON (%v) and could not be kept aside (%v); starting empty", statePath, err, rerr)
			} else {
				log.Printf("slsksource: ERROR: the release state file %s is not valid JSON (%v); kept as %s, starting empty", statePath, err, kept)
			}
		} else {
			// Oldest first, so that the order of use survives a restart.
			sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
			for _, r := range list {
				s.seq++
				s.byID[r.ID] = &entry{rel: r, used: s.seq}
			}
		}
	}
	return s
}

// Add remembers releases. A release whose id is known keeps its files at their
// indexes: a file seen again takes the new attributes, a file not seen before goes
// at the end, none is removed or moved. list is updated to match what is stored (its
// Files and Size), so what a search answers and what Store.Get returns agree.
func (s *Store) Add(list []Release, now time.Time) {
	s.mu.Lock()
	for i := range list {
		r := list[i]
		if old, ok := s.byID[r.ID]; ok {
			r.Files, r.Size = mergeFiles(old.rel.Files, r.Files)
			r.Lossless = mostLossless(r.Files, r.Lossless)
			list[i].Files, list[i].Size, list[i].Lossless = r.Files, r.Size, r.Lossless
		}
		r.Files = append([]File(nil), r.Files...)
		s.seq++
		s.byID[r.ID] = &entry{rel: r, used: s.seq}
	}
	for id, e := range s.byID {
		if now.Sub(e.rel.At) > s.Keep {
			delete(s.byID, id)
		}
	}
	if s.Max > 0 && len(s.byID) > s.Max {
		all := make([]*entry, 0, len(s.byID))
		for _, e := range s.byID {
			all = append(all, e)
		}
		sort.Slice(all, func(i, j int) bool {
			if !all[i].rel.At.Equal(all[j].rel.At) {
				return all[i].rel.At.Before(all[j].rel.At)
			}
			return all[i].used < all[j].used
		})
		for _, e := range all[:len(all)-s.Max] {
			delete(s.byID, e.rel.ID)
		}
	}
	s.dirty = true
	s.schedule()
	s.mu.Unlock()
}

// mostLossless is whether most of the files are lossless, as a search decides it;
// with no files, def.
func mostLossless(files []File, def bool) bool {
	if len(files) == 0 {
		return def
	}
	n := 0
	for _, f := range files {
		if lossless[strings.ToLower(path.Ext(f.Path))] {
			n++
		}
	}
	return n*2 > len(files)
}

// mergeFiles is old with the attributes of files seen again taken from add, and the
// files of add not in old appended in add's order. It returns the files and their size.
func mergeFiles(old, add []File) ([]File, int64) {
	out := append([]File(nil), old...)
	at := make(map[string]int, len(out))
	for i, f := range out {
		at[f.Remote] = i
	}
	for _, f := range add {
		if i, ok := at[f.Remote]; ok {
			f.Path = out[i].Path
			out[i] = f
		} else if len(out) < maxStoredFiles {
			at[f.Remote] = len(out)
			out = append(out, f)
		}
	}
	var size int64
	for _, f := range out {
		size += f.Size
	}
	return out, size
}

// schedule arranges a background write; the caller holds s.mu.
func (s *Store) schedule() {
	if s.path == "" || s.timer {
		return
	}
	s.timer = true
	wait := max(writeGap-time.Since(s.last), 0)
	time.AfterFunc(wait, func() {
		s.Flush()
		s.mu.Lock()
		s.timer = false
		if s.dirty {
			s.schedule()
		}
		s.mu.Unlock()
	})
}

// Flush writes the state file now if anything changed since it was last written.
// Call it before the process exits.
func (s *Store) Flush() {
	if s.path == "" {
		return
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.mu.Lock()
	if !s.dirty {
		s.mu.Unlock()
		return
	}
	s.dirty = false
	all := make([]Release, 0, len(s.byID))
	for _, e := range s.byID {
		all = append(all, e.rel) // Files are never changed in place
	}
	s.mu.Unlock()

	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	err := writeFile(s.path, all)
	s.mu.Lock()
	s.last = time.Now()
	s.writes++
	if err != nil {
		s.dirty = true
	}
	s.mu.Unlock()
}

// writeFile replaces path with the list, whole or not at all.
func writeFile(path string, list []Release) error {
	b, err := json.Marshal(list)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// touch marks an entry as used now; the caller holds s.mu.
func (s *Store) touch(e *entry) {
	s.seq++
	e.used = s.seq
	if now := s.Now(); now.After(e.rel.At) {
		e.rel.At = now
	}
}

// Get is the release with the id; reading it counts as using it.
func (s *Store) Get(id string) (Release, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.byID[id]
	if !ok {
		return Release{}, false
	}
	s.touch(e)
	return e.rel, true
}

// Copy is one user's copy of a file.
type Copy struct {
	User string
	File File
}

// Copies lists other users' copies of f among the remembered releases. A copy
// counts as the same song when its file name matches f's (letters and digits
// only), its size is equal, and sameSong agrees: when both lengths are known
// they differ by no more than 2 s; with either length unknown the name and size
// rule alone decides. At most limit, newest releases first. A release that has
// a copy counts as used.
func (s *Store) Copies(user string, f File, limit int) []Copy {
	want := squashName(f.Path)
	s.mu.Lock()
	defer s.mu.Unlock()
	rels := make([]Release, 0, len(s.byID))
	for _, e := range s.byID {
		if e.rel.User != user {
			rels = append(rels, e.rel)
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
			if f.Size > 0 && g.Size == f.Size && squashName(g.Path) == want && sameSong(f, g) {
				out = append(out, Copy{User: r.User, File: g})
				seen[r.User] = true
				s.touch(s.byID[r.ID])
				break
			}
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// sameSong tells whether two files with the same name and size may be the same
// song. Only two known lengths that differ by more than 2 s say no; with a
// length missing on either side the name and size rule stands.
func sameSong(a, b File) bool {
	if a.Length > 0 && b.Length > 0 {
		d := a.Length - b.Length
		return d >= -2 && d <= 2
	}
	return true
}
