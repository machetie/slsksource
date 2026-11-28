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
)

var trackNo = regexp.MustCompile(`^\s*\d{1,3}(?:\s*[-._)]\s*\d{1,3})?(?:\s*[-._)]+\s*|\s+)`)

// fileStem is a remote file's base name without its extension and without a
// leading track number, as words ("03 - Fade To Black.flac" -> "fade to black").
func fileStem(remote string) string {
	base := remote
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	base = strings.TrimSuffix(base, path.Ext(base))
	if stem := Normalize(trackNo.ReplaceAllString(base, "")); stem != "" {
		return stem
	}
	return Normalize(base)
}

func squash(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// maxRescued is how many other users FindFile returns at most, best first. The
// caller drops the users it already tried, so more than the few it needs are
// returned.
const maxRescued = 12

// FindFile runs one extra Soulseek search for a file whose known uploaders
// have all failed, and returns other users offering the same file: the same
// name (ignoring track number and punctuation), the same extension and the same
// size in bytes. Best first: a free upload slot, the faster
// upload. The search is paid from the same budget as every other; with the
// budget spent it returns ErrTooManySearches and searches nothing, and while
// slskd is known to be logged out it fails at once with ErrNotConnected.
func (s *Searcher) FindFile(ctx context.Context, f library.File) ([]library.Copy, error) {
	text := fileStem(f.Path)
	if text == "" || f.Size <= 0 {
		return nil, nil
	}
	d, ok := s.Daemon()
	if !ok {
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
	res, err := d.Search(ctx, text, quiet, 100)
	s.refundIfNotStarted(slots[0], err)
	if err != nil {
		return nil, err
	}
	if ctx.Err() == nil { // not a search cut short
		s.keepStem(text, res) // for Alternates, should no user have the very same file
	}
	want, ext := squash(text), strings.ToLower(path.Ext(f.Path))
	type cand struct {
		library.Copy
		exact bool
		free  bool
		speed int64
	}
	best := map[string]cand{}
	for _, r := range res {
		for _, g := range r.Files {
			if strings.ToLower(path.Ext(strings.ReplaceAll(g.Filename, `\`, "/"))) != ext || squash(fileStem(g.Filename)) != want {
				continue
			}
			diff := g.Size - f.Size
			if diff < 0 {
				diff = -diff
			}
			// Only the very same bytes: the stream may already be under way and its length is promised.
			if diff != 0 {
				continue
			}
			c := cand{
				Copy:  library.Copy{User: r.Username, File: library.File{Path: f.Path, Remote: g.Filename, Size: g.Size, Length: g.Length, BitRate: g.BitRate, BitDepth: g.BitDepth, SampleRate: g.SampleRate}},
				exact: diff == 0, free: r.HasFreeUploadSlot, speed: r.UploadSpeed,
			}
			if old, seen := best[r.Username]; !seen || better(c.exact, c.free, c.speed, old.exact, old.free, old.speed) {
				best[r.Username] = c
			}
		}
	}
	list := make([]cand, 0, len(best))
	for _, c := range best {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.exact != b.exact || a.free != b.free || a.speed != b.speed {
			return better(a.exact, a.free, a.speed, b.exact, b.free, b.speed)
		}
		return a.User < b.User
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

func better(exactA, freeA bool, speedA int64, exactB, freeB bool, speedB int64) bool {
	if exactA != exactB {
		return exactA
	}
	if freeA != freeB {
		return freeA
	}
	return speedA > speedB
}
