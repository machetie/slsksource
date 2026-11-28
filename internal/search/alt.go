package search

import (
	"context"
	"path"
	"sort"
	"strings"
	"time"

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
	want, have := library.Words(fileStem(f.Path)), library.Words(fileStem(cand))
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
