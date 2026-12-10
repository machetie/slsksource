// Package serve fetches a release's file through slskd and serves its bytes
// to Ether. Ether asks for a URL within 3 s, long before a Soulseek download
// is finished, so the URL is ours: /play reads the file slskd is still
// writing and waits for the bytes that are not there yet.
package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// Daemon is what serve needs from slskd.
type Daemon interface {
	Download(ctx context.Context, user, filename string, size int64) error
	Transfer(ctx context.Context, user, filename string) (slskd.Transfer, bool, error)
}

type Server struct {
	// real is the size slskd reported per remote file name when it differs
	// from the announced one; guarded by mu.
	real map[string]int64

	// found caches the finished path per remote name; miss remembers, per
	// remote name and real size, the folder a scan that found nothing ended
	// in and its modification time, so that the scan is not repeated while
	// that folder is unchanged; scans counts the downloads-folder scans made.
	// fmu guards both maps.
	fmu   sync.Mutex
	found map[string]string
	miss  map[string]missMemo
	scans atomic.Int64

	Daemon        func() Daemon
	DownloadsDir  func() string
	IncompleteDir func() string
	// Stall is how long /play waits for new bytes before it gives up.
	Stall time.Duration
	// Poll is how often it looks for them.
	Poll time.Duration

	// Alternates lists other users' copies of the same file (same name, same
	// size), tried in turn when a download cannot start, never begins or dies.
	Alternates func(user string, f library.File) []Source
	// FirstByte is how long one source may take to deliver its first byte
	// before the next is tried. Ether gives an open 30 s in all.
	FirstByte time.Duration
	// Rescue looks for more users with a file when every known one has failed:
	// one extra Soulseek search, paid from the search budget. nil: none.
	Rescue func(ctx context.Context, f library.File) ([]Source, error)
	// RescueWait bounds that search (0: 7 s).
	RescueWait time.Duration
	// OpenLimit is how long one request waits for its first byte from all the
	// sources together (0: 25 s; Ether gives an open about 30 s).
	OpenLimit time.Duration
	// Budget is the total time one press (the copies of a song tried one after
	// the other) may wait for its first byte (0: 20 s). See budget.go.
	Budget time.Duration
	// BusyWait is the pause between tries when slskd answers that it is busy
	// with another enqueue request (0: 300 ms).
	BusyWait time.Duration

	// AltParallel is how many sources may be asked at once for one file: when
	// the source in use has sent nothing AltStartAfter after slskd took the
	// request, the next alternate is asked as well (up to AltParallel in all),
	// and the first to deliver bytes wins; the others are cancelled. 0 or 1:
	// one at a time, each alternate only after the one before failed.
	AltParallel int
	// AltStartAfter is that wait (0: 3 s). It has no effect at or above FirstByte.
	AltStartAfter time.Duration

	// ReviveEvery is the least time between two looks at slskd's records for
	// one cooling file (0: 2 s).
	ReviveEvery time.Duration

	// now is the clock (nil: time.Now); tests move it.
	now func() time.Time

	mu        sync.Mutex
	plays     map[string]*play      // the file as first asked for -> where it is coming from
	dead      map[deadKey]time.Time // peer+file -> when it last sent nothing (see dead.go)
	lastPrune time.Time
}

func (s *Server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// Source is one user's copy of a file.
type Source struct {
	User string
	File library.File
}

// play is the download behind one requested file: the sources that can supply
// it and the one in use.
type play struct {
	sources []Source
	idx     int
	started time.Time // when slskd was asked for sources[idx]; zero: not asked
	// baseSize is the size of sources[idx]'s partial file when this attempt
	// began (-1: none): bytes already there are old, not this attempt's.
	baseSize int64
	// tried is the users that failed in the current pass, which runs from the
	// end of one cool-down (or a success) to the next failure of every source:
	// none is asked twice in a pass.
	tried map[string]bool
	// lost is the users that lost a race to an alternate in the current pass:
	// they were cancelled, not found silent, so the end of the pass does not
	// remember them as dead.
	lost map[string]bool
	// seen is the bytes slskd last reported for each user's transfer of this
	// file.
	seen map[string]int64
	// looked is the same number as the looks made during the present
	// cool-down found it: the file revives only when it rises between two of
	// them, so a record that froze just before the file cooled does not count.
	looked map[string]int64

	// bad is when each user last failed to deliver this file; for badFor the
	// next attempt starts with someone else.
	bad map[string]time.Time
	// failed is why the last attempt ended with no source left; "" while an
	// attempt is under way or none has failed.
	failed string
	// soft is set when a source in the pass failed for slskd's own trouble
	// (it refused or could not take the request), not because the peer sent
	// nothing; coolSoft is that, kept for the cool-down the pass ended in.
	soft, coolSoft bool
	// rescuedAt is when the rescue search for this file last ran;
	// rescuing is open while it runs.
	rescuedAt time.Time
	rescuing  chan struct{}

	// After every source failed the file cools down: until coolUntil no
	// request reaches slskd, and each one is answered with coolReason.
	// failures counts the all-sources failures since the last success.
	coolUntil  time.Time
	coolReason string
	failures   int
	// lastUsed is when a request last touched this entry.
	lastUsed time.Time

	// asking is set while slskd is being asked for sources[idx]: until it has
	// answered, its transfer records are an earlier attempt's and say nothing.
	asking bool
	// unsure marks an attempt whose request to slskd was cut short (the
	// listener left, or slskd took too long to answer): slskd may have taken
	// it. It stands like any other, and is settled by slskd's record.
	unsure bool
	// why is the latest failure of a source in this pass.
	why string
	// sizeSeen is the largest size any request has seen sizeUser's arriving
	// file at, and grewAt when it was last seen larger than before: a user
	// who has delivered is given up on only after Stall without growth,
	// wherever in the file a request happens to be waiting.
	sizeUser string
	sizeSeen int64
	grewAt   time.Time
	// askedAt is when slskd last answered for the source in use (wall
	// clock): its silence is never counted from before that.
	askedAt time.Time
	// revivedAt is when slskd's records were last read to see whether a
	// cooling file is arriving after all (wall clock; see reviveEvery).
	revivedAt time.Time

	// sides are sources asked besides sources[idx] while it sent nothing
	// (see Server.AltParallel); their users are in tried. sideBusy is set
	// while one is being asked.
	sides    []side
	sideBusy bool
}

// side is an alternate asked in parallel: its index in sources, when it was
// asked, and the size of its partial file then (-1: none).
type side struct {
	idx  int
	at   time.Time
	base int64
}

// canceller is what a Daemon may offer to stop a transfer; slskd's client does.
type canceller interface {
	Cancel(ctx context.Context, user, filename string) error
}

const (
	badFor      = 10 * time.Minute
	rescueEvery = 10 * time.Minute

	coolBase   = 60 * time.Second // after the first all-sources failure, doubling
	coolMax    = 10 * time.Minute
	idleFor    = time.Hour
	pruneEvery = time.Minute

	busyTries = 4

	// restartAfter is how old an attempt may grow before a request looks at
	// it again: slskd is asked anew only if it no longer has the transfer.
	restartAfter = 10 * time.Minute
	// unsureFor is how long an attempt cut short is left alone before slskd's
	// record settles whether it exists.
	unsureFor = 5 * time.Second

	// endedPrefix opens the failure text of a transfer slskd ended; the
	// transfer's state follows it.
	endedPrefix = "slskd ended the transfer: "
	// refusedPrefix opens the failure text of a request slskd would not take.
	refusedPrefix = "slskd refused the transfer ("
	// noBase is baseSize while the source in use has not been asked yet: no
	// size of its partial file counts as growth.
	noBase = int64(math.MaxInt64)
	// reviveWithin bounds one look at slskd's records for a cooling file.
	reviveWithin = 1500 * time.Millisecond
)

// CoolingError is the answer to a request for a file whose uploaders all
// failed lately: slskd is not asked again until the cool-down ends.
type CoolingError struct{ Reason string }

func (e *CoolingError) Error() string { return e.Reason }

// coolDuration is how long the file rests after its failures-th failure in a
// row; an uploader that refused outright rests for the most.
func coolDuration(failures int, why string) time.Duration {
	// Only slskd's own verdict counts: a file name may hold any word.
	if state, ok := strings.CutPrefix(why, endedPrefix); ok && strings.Contains(state, "Rejected") {
		return coolMax
	}
	d := coolBase
	for i := 1; i < failures && d < coolMax; i++ {
		d *= 2
	}
	return min(d, coolMax)
}

// choose points idx at the next source to ask: one not tried in this pass,
// preferring a user who has not failed lately (from idx on, then from the
// start) and otherwise the first one in order. It reports false when every
// source has been tried.
//
// dead says whether a source is remembered as sending nothing for this very
// file (nil: none is): those are asked last, and only when nobody else is left,
// so that a pass over only dead sources still ends and cools down.
func (p *play) choose(now time.Time, dead func(Source) bool) bool {
	untried := func(i int) bool { return !p.tried[p.sources[i].User] }
	good := func(i int) bool {
		t, bad := p.bad[p.sources[i].User]
		return !bad || now.Sub(t) >= badFor
	}
	n := len(p.sources)
	for _, strict := range []bool{true, false} {
		alive := func(i int) bool { return !strict || dead == nil || !dead(p.sources[i]) }
		for k := 0; k < n; k++ {
			i := (p.idx + k) % n
			if untried(i) && good(i) && alive(i) {
				p.idx = i
				return true
			}
		}
		for i := 0; i < n; i++ {
			if untried(i) && alive(i) {
				p.idx = i
				return true
			}
		}
	}
	return false
}

// deadNow is the dead test for choose and pickSide at now. The caller holds mu.
func (s *Server) deadNow(now time.Time) func(Source) bool {
	return func(src Source) bool { return s.isDead(src, now) }
}

// exhaust ends a pass in which no source delivered: the file cools down for
// longer each time. The caller holds mu.
func (s *Server) exhaust(p *play, why string) time.Duration {
	p.failed, p.started, p.baseSize, p.looked = why, time.Time{}, noBase, nil
	s.dropSides(p)
	p.failures++
	p.tried, p.why = nil, ""
	lost := p.lost
	p.lost = nil
	d := coolDuration(p.failures, why)
	p.coolUntil, p.coolReason = s.clock().Add(d), why
	p.coolSoft, p.soft = p.soft, false
	for _, src := range p.sources {
		if lost[src.User] {
			continue // it lost a race to an alternate; it was never found silent
		}
		s.markDead(src) // a pass that ended with no delivery: each source failed for this file
	}
	return d
}

// partialSize is the size of the source's partial file, -1 when there is none.
func (s *Server) partialSize(src Source) int64 {
	if p, ok := s.partial(src.User, src.File); ok {
		if st, err := os.Stat(p); err == nil {
			return st.Size()
		}
	}
	return -1
}

func (s *Server) rescueWait() time.Duration {
	if s.RescueWait > 0 {
		return s.RescueWait
	}
	return 7 * time.Second
}

func (s *Server) openLimit() time.Duration {
	if s.OpenLimit > 0 {
		return s.OpenLimit
	}
	return 25 * time.Second
}

func (s *Server) firstByte() time.Duration {
	if s.FirstByte > 0 {
		return s.FirstByte
	}
	return 9 * time.Second
}

func (s *Server) altStart() time.Duration {
	if s.AltStartAfter > 0 {
		return s.AltStartAfter
	}
	return 3 * time.Second
}

func (s *Server) stall() time.Duration {
	if s.Stall > 0 {
		return s.Stall
	}
	return 90 * time.Second
}

func (s *Server) poll() time.Duration {
	if s.Poll > 0 {
		return s.Poll
	}
	return 200 * time.Millisecond
}

// sameName compares file names the way slskd's renaming leaves them
// comparable: it replaces characters a file system refuses, so only letters
// and digits are trusted.
func sameName(a, b string) bool { return squash(a) == squash(b) }

func squash(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func remoteParts(remote string) []string {
	return strings.FieldsFunc(remote, func(r rune) bool { return r == '\\' || r == '/' })
}

func findIn(dir, name string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		// Regular files only: a symlink in the folder could point outside it.
		if e.Type().IsRegular() && sameName(e.Name(), name) {
			return filepath.Join(dir, e.Name()), true
		}
	}
	return "", false
}

// findDir is dir/name, matched as sameName matches.
func findDir(dir, name string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if e.IsDir() && sameName(e.Name(), name) {
			return filepath.Join(dir, e.Name()), true
		}
	}
	return "", false
}

// Complete is the finished download of a file, if slskd has it: it keeps a
// finished file in <downloads>/<the remote folder's own name>/.
func (s *Server) Complete(user string, f library.File) (string, bool) {
	fk := user + "\x00" + f.Remote
	// A path found before is checked with one stat, not a new scan.
	s.fmu.Lock()
	cached := s.found[fk]
	s.fmu.Unlock()
	if cached != "" {
		if st, err := os.Lstat(cached); err == nil && st.Mode().IsRegular() && s.sizeFinished(user, f, st.Size()) {
			return cached, true
		}
		s.fmu.Lock()
		delete(s.found, fk)
		s.fmu.Unlock()
	}
	key := fk + "\x00" + strconv.FormatInt(s.realSize(user, f), 10)
	s.fmu.Lock()
	m := s.miss[key]
	s.fmu.Unlock()
	if m.dir != "" {
		// Nothing was there when the folder last looked the same; a file moved
		// in (slskd renames a finished download into place) changes its mtime.
		// A time too close to the scan proves little (coarse clocks).
		if st, err := os.Stat(m.dir); err == nil && st.ModTime().Equal(m.mtime) && m.at.Sub(m.mtime) > 2*time.Second {
			return "", false
		}
	}
	// What the scan will look at is read before it, so that a file moved in
	// meanwhile changes the time that is compared next.
	at := time.Now()
	var memo missMemo
	if folder := s.foundFolder(f); folder != "" {
		if st, err := os.Stat(folder); err == nil {
			memo = missMemo{dir: folder, mtime: st.ModTime(), at: at}
		}
	} else if st, err := os.Stat(s.DownloadsDir()); err == nil {
		memo = missMemo{dir: s.DownloadsDir(), mtime: st.ModTime(), at: at}
	}
	p, ok := s.scanComplete(user, f)
	if !ok {
		s.fmu.Lock()
		if s.miss == nil || len(s.miss) > 4096 {
			s.miss = map[string]missMemo{}
		}
		if memo.dir != "" {
			s.miss[key] = memo
		}
		s.fmu.Unlock()
	}
	if ok {
		s.fmu.Lock()
		if s.found == nil || len(s.found) > 4096 {
			s.found = map[string]string{}
		}
		s.found[fk] = p
		s.fmu.Unlock()
	}
	return p, ok
}

type missMemo struct {
	dir   string
	mtime time.Time
	at    time.Time
}

// foundFolder is the remote folder's own folder inside the downloads folder, "" when absent.
func (s *Server) foundFolder(f library.File) string {
	parts := remoteParts(f.Remote)
	if len(parts) < 2 {
		return ""
	}
	dir, _ := findDir(s.DownloadsDir(), parts[len(parts)-2])
	return dir
}

// scanComplete looks through the downloads folder for the finished file.
func (s *Server) scanComplete(user string, f library.File) (string, bool) {
	s.scans.Add(1)
	parts := remoteParts(f.Remote)
	if len(parts) < 2 {
		return "", false
	}
	dir, ok := findDir(s.DownloadsDir(), parts[len(parts)-2])
	if !ok {
		return "", false
	}
	p, ok := findIn(dir, parts[len(parts)-1])
	if !ok {
		return "", false
	}
	st, err := os.Stat(p)
	if err != nil || !s.sizeFinished(user, f, st.Size()) {
		return "", false
	}
	return p, true
}

// sizeFinished says whether a file of n bytes is the whole file: only when n is
// positive and equals a known expected size (announced or learned). An empty
// file, or one of unknown expected size, is never finished by size alone.
func (s *Server) sizeFinished(user string, f library.File, n int64) bool {
	if n <= 0 {
		return false
	}
	if f.Size > 0 && n == f.Size {
		return true
	}
	real := s.realSize(user, f)
	return real > 0 && n == real
}

// realSize is the size slskd reported for the file's transfer when it differs
// from the announced one (a peer may change a file after sharing it); 0 when
// unknown.
func (s *Server) realSize(user string, f library.File) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.real[user+"\x00"+f.Remote]
}

// learnSize remembers the size slskd's record gives for f. A finished, successful
// transfer's byte count is the most reliable; before that the record's size.
func (s *Server) learnSize(user string, f library.File, tr slskd.Transfer) {
	n := tr.Size
	if tr.Done() && tr.Succeeded() && tr.BytesTransferred > 0 {
		n = tr.BytesTransferred
	}
	if n <= 0 || n == f.Size {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.real == nil {
		s.real = map[string]int64{}
	}
	if len(s.real) > 2048 {
		s.real = map[string]int64{}
	}
	s.real[user+"\x00"+f.Remote] = n
}

// sizeNow is the size the answer for f is sent with: the real size when
// slskd's record says it differs from the announced one, else the announced.
func (s *Server) sizeNow(ctx context.Context, user string, f library.File) int64 {
	src, _, _, _, _ := s.attempt(user, f)
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if tr, ok, err := s.Daemon().Transfer(cctx, src.User, src.File.Remote); err == nil && ok {
		s.learnSize(src.User, src.File, tr)
	}
	if n := s.realSize(src.User, src.File); n > 0 {
		return n
	}
	return f.Size
}

// partial is the file slskd is writing: <incomplete>/<user>/<remote folders>/.
// slskd leaves out some leading remote folders (a share's "@@..." root), so the
// remote folders are tried from each starting point.
func (s *Server) partial(user string, f library.File) (string, bool) {
	parts := remoteParts(f.Remote)
	if len(parts) < 2 {
		return "", false
	}
	userDir, ok := findDir(s.IncompleteDir(), user)
	if !ok {
		return "", false
	}
	dirs, name := parts[:len(parts)-1], parts[len(parts)-1]
	for skip := 0; skip <= len(dirs); skip++ {
		dir, ok := userDir, true
		for _, seg := range dirs[skip:] {
			if dir, ok = findDir(dir, seg); !ok {
				break
			}
		}
		if !ok {
			continue
		}
		if p, found := findIn(dir, name); found {
			return p, true
		}
	}
	return "", false
}

// state is the play for a requested file, made on first use. The caller holds mu.
func (s *Server) state(user string, f library.File) *play {
	key := user + "\x00" + f.Remote
	if s.plays == nil {
		s.plays = map[string]*play{}
	}
	now := s.clock()
	p := s.plays[key]
	if p == nil {
		p = &play{sources: []Source{{User: user, File: f}}}
		if s.Alternates != nil {
			p.sources = append(p.sources, s.Alternates(user, f)...)
		}
		s.plays[key] = p
	}
	p.lastUsed = now
	s.prune(now)
	return p
}

// prune drops the plays nobody has asked for in an hour that have nothing
// running and no cool-down left to remember; at most once a minute.
func (s *Server) prune(now time.Time) {
	if now.Sub(s.lastPrune) < pruneEvery {
		return
	}
	s.lastPrune = now
	for k, p := range s.plays {
		if now.Sub(p.lastUsed) >= idleFor && p.rescuing == nil && !now.Before(p.coolUntil) &&
			(p.started.IsZero() || now.Sub(p.started) >= 10*time.Minute) {
			delete(s.plays, k)
		}
	}
}

// coolingState is Cooling without the look at slskd's records.
func (s *Server) coolingState(user string, f library.File) (reason string, ok bool) {
	if _, done := s.finished(user, f); done {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	if !s.clock().Before(p.coolUntil) || !s.allDead(p, s.clock()) {
		// Not cooling, or some source has not failed for this file: it is
		// asked, whatever the others did.
		return "", false
	}
	return p.coolReason, true
}

// Cooling says whether the file is resting after every uploader failed, and why.
func (s *Server) Cooling(user string, f library.File) (reason string, ok bool) {
	reason, ok = s.coolingState(user, f)
	if !ok {
		return "", false
	}
	if s.revive(context.Background(), user, f) {
		return "", false
	}
	return reason, true
}

// CoolingQuick is Cooling for a request that must not wait: the look at
// slskd's records (which can take over a second) runs in the background, and
// a revival it finds is seen by the next call.
func (s *Server) CoolingQuick(user string, f library.File) (reason string, ok bool) {
	reason, ok = s.coolingState(user, f)
	if ok {
		go s.revive(context.Background(), user, f)
	}
	return reason, ok
}

// CoolingSoft is whether the cool-down of the file followed a failure that
// was slskd's own trouble (a refused or failed request), not a peer sending
// nothing: such a file is not "gone".
func (s *Server) CoolingSoft(user string, f library.File) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state(user, f).coolSoft
}

// inProgress is a transfer slskd reports as under way with bytes moved. A
// record alone proves little (it can be stuck, or an old one): callers look
// for the byte count rising between two looks.
func inProgress(tr slskd.Transfer) bool {
	return tr.BytesTransferred > 0 && strings.Contains(tr.State, "InProgress")
}

// reviveEvery is the least time between two looks at slskd's records for one
// cooling file, however many requests ask.
func (s *Server) reviveEvery() time.Duration {
	if s.ReviveEvery > 0 {
		return s.ReviveEvery
	}
	return 2 * time.Second
}

// revive ends the cool-down of a file whose download is in fact flowing: a
// transfer slskd holds for one of its sources is in progress and has moved
// bytes since it was last looked at. slskd answers from its own records, so
// the uploader is not contacted. The play is pointed at that source; slskd is
// not asked to download anything.
func (s *Server) revive(ctx context.Context, user string, f library.File) bool {
	s.mu.Lock()
	p := s.state(user, f)
	if time.Since(p.revivedAt) < s.reviveEvery() {
		s.mu.Unlock()
		return false // looked a moment ago: one look serves every request
	}
	p.revivedAt = time.Now()
	sources := append([]Source(nil), p.sources...)
	s.mu.Unlock()
	// One short deadline for all the sources: Ether gives an open 3 s.
	ctx, cancel := context.WithTimeout(ctx, reviveWithin)
	defer cancel()
	for _, src := range sources {
		if ctx.Err() != nil {
			break
		}
		tr, ok, err := s.Daemon().Transfer(ctx, src.User, src.File.Remote)
		if err != nil || !ok {
			continue
		}
		size := s.partialSize(src) // what is on disk now is not yet this revival's doing
		s.mu.Lock()
		p := s.state(user, f)
		prev, seen := p.looked[src.User]
		// Two looks with the count risen: a record seen for the first time
		// may be a stuck one.
		moving := inProgress(tr) && seen && tr.BytesTransferred > prev
		if p.looked == nil {
			p.looked = map[string]int64{}
		}
		p.looked[src.User] = tr.BytesTransferred
		if p.seen == nil {
			p.seen = map[string]int64{}
		}
		p.seen[src.User] = tr.BytesTransferred
		if moving {
			for i := range p.sources {
				if p.sources[i].User == src.User {
					p.idx = i
				}
			}
			p.coolUntil, p.coolReason, p.failed = time.Time{}, "", ""
			s.clearDead(src)
			p.started, p.baseSize, p.tried, p.why, p.asking, p.unsure = s.clock(), size, nil, "", false, false
			log.Printf("slsksource: %s from %s is arriving after all (%d bytes); cool-down ended", path.Base(f.Path), src.User, tr.BytesTransferred)
			s.mu.Unlock()
			return true
		}
		s.mu.Unlock()
	}
	return false
}

// note remembers how many bytes slskd has moved for a user's transfer.
func (s *Server) note(user string, f library.File, from string, n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	if p.seen == nil {
		p.seen = map[string]int64{}
	}
	p.seen[from] = n
}

// succeeded forgets the failures: bytes arrived.
func (s *Server) succeeded(user string, f library.File) {
	s.clearDeadFinished(user, f)
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	p.failures, p.coolUntil, p.coolReason, p.tried, p.why = 0, time.Time{}, "", nil, ""
	p.lost = nil
	s.clearDead(p.sources[p.idx]) // its bytes arrived: it is not dead for this file
	s.dropSides(p)                // the source in use delivered: the others are not wanted
}

// growth notes the size of src's arriving file as a request sees it, and
// returns when it was last seen to change (the first sight counts, and so
// does a file that starts again from nothing), or when the source was asked
// if that is later.
func (s *Server) growth(user string, f library.File, src Source, size int64) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	// Wall time, like the Stall it is measured against.
	if now := time.Now(); p.sizeUser != src.User {
		p.sizeUser, p.sizeSeen, p.grewAt = src.User, size, now
	} else if size != p.sizeSeen {
		p.sizeSeen, p.grewAt = size, now
	}
	if p.askedAt.After(p.grewAt) {
		return p.askedAt
	}
	return p.grewAt
}

// grew is whether a partial file is bigger than base, its size when the
// attempt began: only then are its bytes this attempt's.
func grew(partialPath string, base int64) bool {
	if partialPath == "" {
		return false
	}
	st, err := os.Stat(partialPath)
	return err == nil && st.Size() > 0 && st.Size() > base
}

// download asks slskd for a file, trying again a few times when slskd is busy
// with another enqueue request.
func (s *Server) download(ctx context.Context, src Source) error {
	wait := s.BusyWait
	if wait <= 0 {
		wait = 300 * time.Millisecond
	}
	var err error
	for try := 0; try < busyTries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return err // still "busy": slskd took nothing
			case <-time.After(wait):
			}
		}
		err = s.Daemon().Download(ctx, src.User, src.File.Remote, src.File.Size)
		if !errors.Is(err, slskd.ErrBusy) {
			return err
		}
	}
	return err
}

// attempt is the source in use for a requested file, whether slskd is still
// being asked for it, and the size its partial file had when it was asked
// (-1: none). The three are read together: another request may move the play
// to the next source at any moment.
//
// none is true when slskd has not been asked for the source at all: nothing
// is under way, so there is nothing to wait for and nobody to blame.
// unsure is true for an attempt whose request was cut short: only slskd's
// record, read by Start, settles it.
func (s *Server) attempt(user string, f library.File) (src Source, asking, none, unsure bool, base int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	return p.sources[p.idx], p.asking, p.started.IsZero() && !p.asking, p.unsure, p.baseSize
}

// timedOut is a request that ended by time rather than by an answer.
func timedOut(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
}

// standing looks in slskd's records (the uploader is not contacted) for a
// transfer of src that is still under way: queued, requested or moving.
// known is false when slskd could not be read.
func (s *Server) standing(ctx context.Context, src Source) (alive, known bool) {
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tr, ok, err := s.Daemon().Transfer(cctx, src.User, src.File.Remote)
	if err != nil {
		return false, false
	}
	return ok && !tr.Done(), true
}

// ask sends the download request for the source in use. Should the daemon
// panic, the attempt is taken back so that no reader waits on it for ever.
func (s *Server) ask(ctx context.Context, user string, f library.File, src Source) error {
	done := false
	defer func() {
		if done {
			return
		}
		s.mu.Lock()
		if p := s.state(user, f); p.sources[p.idx] == src && p.asking {
			p.asking, p.started = false, time.Time{}
		}
		s.mu.Unlock()
	}()
	err := s.download(ctx, src)
	done = true
	return err
}

// clearDeadFinished forgets the dead mark of every source whose finished copy
// is there: a file that arrived whole, even before anyone saw it growing, is
// not from a dead peer.
func (s *Server) clearDeadFinished(user string, f library.File) {
	s.mu.Lock()
	sources := append([]Source{}, s.state(user, f).sources...)
	s.mu.Unlock()
	var done []Source
	for _, src := range sources {
		if _, ok := s.Complete(src.User, src.File); ok {
			done = append(done, src)
		}
	}
	if len(done) == 0 {
		return
	}
	s.mu.Lock()
	for _, src := range done {
		s.clearDead(src)
	}
	s.mu.Unlock()
}

// finished is any source's finished download of the file.
func (s *Server) finished(user string, f library.File) (string, bool) {
	s.mu.Lock()
	sources := append([]Source{}, s.state(user, f).sources...)
	s.mu.Unlock()
	for _, src := range sources {
		if p, ok := s.Complete(src.User, src.File); ok {
			return p, true
		}
	}
	return "", false
}

// Finished is whether a finished download of f is on disk, from any of its sources.
func (s *Server) Finished(user string, f library.File) bool {
	_, ok := s.finished(user, f)
	return ok
}

// Start makes sure the file is downloaded or being downloaded, from the user
// asked for or, when slskd cannot reach that user, from the next one who has
// the same file. It returns once a download is accepted; asking twice for the
// same file starts one download. When no user is left it returns an error at
// once.
func (s *Server) Start(ctx context.Context, user string, f library.File) error {
	if _, ok := s.finished(user, f); ok {
		return nil
	}
	// Every pass either returns or moves to a user not tried yet, so the
	// loop ends; the bound is a safeguard.
	for tries := 0; tries < 16; tries++ {
		if err := ctx.Err(); err != nil {
			return err // nobody is asked for a listener who has left
		}
		s.mu.Lock()
		p := s.state(user, f)
		now := s.clock()
		if now.Before(p.coolUntil) && !s.allDead(p, now) {
			// Some source has not failed for this file (a copy found since, or one
			// whose mark expired or was cleared): the cool-down does not apply to it.
			// The pass starts over; failures keeps counting.
			p.coolUntil, p.coolReason, p.failed = time.Time{}, "", ""
		}
		if now.Before(p.coolUntil) {
			reason := p.coolReason
			s.mu.Unlock()
			if s.revive(ctx, user, f) {
				continue
			}
			return &CoolingError{Reason: reason}
		}
		if p.asking {
			s.mu.Unlock()
			return nil // another request is asking slskd right now
		}
		if !p.started.IsZero() {
			// An attempt stands. It is left alone unless it was cut short and
			// is due to be settled, or has grown old.
			src, since, age := p.sources[p.idx], p.started, now.Sub(p.started)
			settle, old := p.unsure && age >= unsureFor, age >= restartAfter
			s.mu.Unlock()
			if !settle && !old {
				return nil
			}
			alive, known := s.standing(ctx, src)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.mu.Lock()
			p = s.state(user, f)
			if p.sources[p.idx] != src || p.started != since || p.asking {
				s.mu.Unlock()
				continue // another request dealt with it meanwhile
			}
			switch {
			case alive:
				// slskd has it queued or moving: asking again would only
				// send the user a second request for the same file.
				// Confirmed (or still alive): its waits count from now.
				p.unsure, p.started, p.askedAt = false, s.clock(), time.Now()
				s.mu.Unlock()
				return nil
			case !known:
				s.mu.Unlock()
				return nil // slskd cannot be read: nothing is learned, nobody asked
			case settle:
				// The request most likely reached slskd and came to nothing:
				// the user counts as asked, and is not asked again in this pass.
				s.mu.Unlock()
				why := "slskd has no transfer under way for it"
				if !s.next(ctx, user, f, src, why) {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					return errors.New(why)
				}
				continue
			default: // old and gone: start over
				p.started, p.unsure = time.Time{}, false
				s.mu.Unlock()
				continue
			}
		}
		if !p.choose(now, s.deadNow(now)) { // every source failed in this pass already
			if ch := p.rescuing; ch != nil {
				// Another request is searching for more users: the pass is
				// not over until it has answered.
				s.mu.Unlock()
				select {
				case <-ch:
					continue
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			why := p.why
			if why == "" {
				why = "no source accepted the download"
			}
			d := s.exhaust(p, why)
			log.Printf("slsksource: %s: %s; no other user has this file; not asking again for %s", path.Base(f.Path), why, d)
			s.mu.Unlock()
			return errors.New(why)
		}
		src := p.sources[p.idx]
		p.started, p.failed, p.asking, p.unsure, p.baseSize = now, "", true, false, noBase
		s.mu.Unlock()
		// Readers wait while asking is set, so the directory can be read
		// without the lock.
		base := s.partialSize(src)
		s.mu.Lock()
		if p = s.state(user, f); p.sources[p.idx] == src && p.asking {
			p.baseSize = base
		}
		s.mu.Unlock()
		err := s.ask(ctx, user, f, src)
		s.mu.Lock()
		p = s.state(user, f)
		mine := p.sources[p.idx] == src && p.asking
		if mine {
			p.asking = false
		}
		cut := ctx.Err() != nil || timedOut(err)
		switch {
		case err == nil:
			if mine {
				p.started, p.askedAt = s.clock(), time.Now() // the wait for the first byte starts at slskd's answer
			}
			s.mu.Unlock()
			log.Printf("slsksource: download started: %s from %s (%d bytes)", path.Base(strings.ReplaceAll(src.File.Remote, "\\", "/")), src.User, src.File.Size)
			return nil
		case errors.Is(err, slskd.ErrBusy), !cut && (errors.Is(err, slskd.ErrUnreachable) || errors.Is(err, slskd.ErrNotConnected)):
			// slskd's own state, and it took nothing: the attempt never
			// existed. Nobody is marked bad and nothing cools down.
			if mine {
				p.started = time.Time{}
			}
			s.mu.Unlock()
			return err
		case cut:
			// The listener left, or slskd took too long, while it was being
			// asked. That says nothing about this user, but slskd may have
			// taken the request: the attempt stands, unsure, and is settled
			// by slskd's record instead of by asking the user a second time.
			if mine {
				p.started, p.unsure = s.clock(), true
			}
			s.mu.Unlock()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		s.mu.Unlock()
		why := refusedPrefix + err.Error() + ")"
		if !s.next(ctx, user, f, src, why) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.New(why)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.New("no source accepted the download")
}

// next gives up on from and moves the play to the following source. When from
// was the last one it runs one rescue search for more users (once per file
// per 10 minutes). It reports false when nobody is left; the play then fails
// at once, and starts over, with someone other than from first, on a later
// request.
func (s *Server) next(ctx context.Context, user string, f library.File, from Source, why string) bool {
	name := path.Base(f.Path)
	marked := false
	for {
		s.mu.Lock()
		p := s.state(user, f)
		if p.sources[p.idx] != from {
			s.mu.Unlock()
			return true // another reader already moved on
		}
		if p.failed != "" {
			s.mu.Unlock()
			return false // this failure is already counted
		}
		if marked && !p.tried[from.User] {
			// The pass started over while this request waited: from delivered
			// after all. There is nothing left to give up on.
			s.mu.Unlock()
			return true
		}
		now := s.clock()
		if !marked {
			// from failed: that is a fact about this attempt, whoever was
			// listening and whatever becomes of this request. The marks are
			// made once and never taken back.
			marked = true
			if p.bad == nil {
				p.bad = map[string]time.Time{}
			}
			if p.tried == nil {
				p.tried = map[string]bool{}
			}
			p.bad[from.User] = now
			p.tried[from.User] = true
			switch {
			case ctx.Err() != nil:
				// The listener left: that says nothing of from.
			case strings.HasPrefix(why, refusedPrefix):
				p.soft = true // slskd's trouble, not from's silence
			default:
				s.markDead(from)
			}
			p.why, p.asking, p.unsure = why, false, false
		}
		if len(p.sides) > 0 {
			// An alternate was asked while from sent nothing: it is the next
			// source, already asked. Nobody is asked again, no search is run.
			w := p.sides[0]
			p.sides = p.sides[1:]
			s.dropSides(p)
			s.takeSide(p, w, now)
			log.Printf("slsksource: %s from %s: %s; %s was asked meanwhile and is now the source", name, from.User, why, p.sources[p.idx].User)
			s.mu.Unlock()
			return true
		}
		was := p.idx
		if p.choose(now, s.deadNow(now)) {
			if left, ok := BudgetLeft(ctx); ok && left < s.HopNeeds() {
				// The next copy would not get its first-byte wait: the press ends
				// here. The failure stands (from is marked); the next request starts
				// with the next source.
				p.idx = was
				if p.rescuing == nil {
					p.started = time.Time{}
				}
				log.Printf("slsksource: %s from %s: %s; no time left for another copy", name, from.User, why)
				s.mu.Unlock()
				return false
			}
			p.started, p.baseSize = time.Time{}, noBase
			log.Printf("slsksource: %s from %s: %s; trying %s", name, from.User, why, p.sources[p.idx].User)
			s.mu.Unlock()
			return true
		}
		// Nobody is left. Ending the pass (a rescue search, a cool-down) is
		// for a listener who is still there: one who has left leaves it to
		// the next request, which finds every source tried.
		if ctx.Err() != nil {
			if p.rescuing == nil {
				p.started = time.Time{} // the attempt is over
			}
			s.mu.Unlock()
			return false
		}
		if ch := p.rescuing; ch != nil { // another request is searching
			s.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
			}
			continue // the checks above settle what happened meanwhile
		}
		rescueFor, fits := s.SearchTime(ctx, s.rescueWait())
		if !fits && s.Rescue != nil && now.Sub(p.rescuedAt) >= rescueEvery {
			log.Printf("slsksource: %s: no time left for another copy; no rescue search", name)
		}
		if s.Rescue != nil && fits && now.Sub(p.rescuedAt) >= rescueEvery {
			ch := make(chan struct{})
			p.rescuing, p.rescuedAt = ch, now
			known := map[string]bool{}
			for _, src := range p.sources {
				known[src.User] = true
			}
			s.mu.Unlock()
			sizeBefore := s.partialSize(from)
			rctx, cancel := context.WithTimeout(ctx, rescueFor)
			found, err := s.rescue(rctx, f)
			cancel()
			// A user judged too slow may have begun to deliver meanwhile.
			_, done := s.Complete(from.User, from.File)
			late := done || s.partialSize(from) > max(sizeBefore, 0)
			s.mu.Lock()
			p.rescuing = nil
			close(ch)
			if late && p.failed == "" && p.sources[p.idx] == from && p.tried[from.User] {
				// Its bytes arrived while the search ran: it is not given up
				// on, and the marks against it are withdrawn (it did not fail).
				delete(p.tried, from.User)
				delete(p.bad, from.User)
				s.clearDead(from)
				p.why = ""
				log.Printf("slsksource: %s from %s: arriving after all", name, from.User)
			}
			var added []Source
			for _, src := range found {
				if !known[src.User] {
					known[src.User] = true
					added = append(added, src)
				}
			}
			p.sources = append(p.sources, added...)
			switch {
			case p.failed != "" || p.sources[p.idx] != from:
				s.mu.Unlock()
				return p.failed == "" // counted already, or moved on, meanwhile
			case !p.tried[from.User]:
				s.mu.Unlock()
				return true // from delivered while the search ran
			case ctx.Err() != nil:
				// The listener left while searching: the search told nothing.
				// A request still waiting on it takes the search over; if
				// there is none, the next request ends the pass.
				p.rescuedAt = time.Time{}
				p.started = time.Time{}
				s.mu.Unlock()
				return false
			case err != nil:
				log.Printf("slsksource: %s: rescue search did not run: %v", name, err)
				// Nothing was learned: allow another try in half a minute, not in ten.
				p.rescuedAt = s.clock().Add(30*time.Second - rescueEvery)
			case len(added) == 0:
				log.Printf("slsksource: %s: rescue search found no other user with it", name)
			default:
				log.Printf("slsksource: %s: rescue search found %d other users with it", name, len(added))
			}
			if len(added) > 0 && p.choose(s.clock(), s.deadNow(s.clock())) {
				p.started, p.baseSize = time.Time{}, noBase
				log.Printf("slsksource: %s from %s: %s; trying %s", name, from.User, why, p.sources[p.idx].User)
				s.mu.Unlock()
				return true
			}
		}
		d := s.exhaust(p, why)
		log.Printf("slsksource: %s from %s: %s; no other user has this file; not asking again for %s", name, from.User, why, d)
		s.mu.Unlock()
		return false
	}
}

// takeSide makes an alternate that was asked in parallel the source in use,
// with its own base size and a fresh first-byte wait. The caller holds mu.
func (s *Server) takeSide(p *play, w side, now time.Time) {
	p.idx, p.started, p.askedAt, p.baseSize = w.idx, now, time.Now(), w.base
	p.asking, p.unsure = false, false
}

// dropSides forgets the alternates asked in parallel and asks slskd to cancel
// and remove their transfers, off the caller's path. The caller holds mu.
func (s *Server) dropSides(p *play) {
	if len(p.sides) == 0 {
		return
	}
	var gone []Source
	for _, sd := range p.sides {
		gone = append(gone, p.sources[sd.idx])
	}
	p.sides = nil
	s.cancelAsync(gone)
}

// cancelAsync cancels slskd's transfers for srcs, unless the file arrived
// whole. It is best effort: slskd that cannot cancel leaves them to its queue.
func (s *Server) cancelAsync(srcs []Source) {
	c, ok := s.Daemon().(canceller)
	if !ok || len(srcs) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, src := range srcs {
			if _, done := s.Complete(src.User, src.File); done {
				continue
			}
			if err := c.Cancel(ctx, src.User, src.File.Remote); err != nil {
				log.Printf("slsksource: cancelling %s from %s: %v", path.Base(strings.ReplaceAll(src.File.Remote, "\\", "/")), src.User, err)
			}
		}
	}()
}

// pickSide is the index of the next alternate to ask beside sources[idx]: one
// not tried in this pass, preferring a user who has not failed lately; -1 when
// there is none. The caller holds mu.
func (p *play) pickSide(now time.Time, dead func(Source) bool) int {
	n := len(p.sources)
	for _, lately := range []bool{false, true} {
		for k := 1; k < n; k++ {
			i := (p.idx + k) % n
			u := p.sources[i].User
			if p.tried[u] || u == p.sources[p.idx].User || dead != nil && dead(p.sources[i]) {
				continue
			}
			if t, bad := p.bad[u]; bad && now.Sub(t) < badFor && !lately {
				continue
			}
			return i
		}
	}
	return -1
}

// startSide asks the next alternate as well when the source in use, which
// slskd took AltStartAfter ago, has sent nothing. It does nothing with
// AltParallel of 1 or less. The alternate's user counts as tried, so it is
// never asked twice in the pass; no rescue search is run for it.
func (s *Server) startSide(ctx context.Context, user string, f library.File, primary Source) {
	if s.AltParallel <= 1 || s.altStart() >= s.firstByte() {
		return
	}
	s.mu.Lock()
	p := s.state(user, f)
	now := s.clock()
	if p.sources[p.idx] != primary || p.asking || p.unsure || p.started.IsZero() || p.sideBusy || p.failed != "" ||
		now.Before(p.coolUntil) || len(p.sides) >= s.AltParallel-1 || now.Sub(p.started) < s.altStart() {
		s.mu.Unlock()
		return
	}
	i := p.pickSide(now, s.deadNow(now))
	if i < 0 {
		s.mu.Unlock()
		return
	}
	src := p.sources[i]
	if p.tried == nil {
		p.tried = map[string]bool{}
	}
	p.tried[src.User] = true
	p.sideBusy = true
	s.mu.Unlock()

	base := s.partialSize(src)
	err := s.download(ctx, src)

	s.mu.Lock()
	p.sideBusy = false
	now = s.clock()
	still := p.sources[p.idx] == primary && p.failed == "" && !now.Before(p.coolUntil) && p.tried[src.User]
	switch {
	case err == nil && still:
		p.sides = append(p.sides, side{idx: i, at: now, base: base})
		s.mu.Unlock()
		log.Printf("slsksource: %s from %s: nothing after %s; also asking %s", path.Base(f.Path), primary.User, s.altStart(), src.User)
		return
	case err == nil:
		s.mu.Unlock() // the play moved on while this was asked
		s.cancelAsync([]Source{src})
		return
	}
	cut := ctx.Err() != nil || timedOut(err)
	if errors.Is(err, slskd.ErrBusy) || errors.Is(err, slskd.ErrUnreachable) || errors.Is(err, slskd.ErrNotConnected) || cut {
		delete(p.tried, src.User) // slskd's state, not the user's: nobody was asked
	} else {
		if p.bad == nil {
			p.bad = map[string]time.Time{}
		}
		p.bad[src.User] = now
		s.markDead(src)
	}
	s.mu.Unlock()
	if cut {
		s.cancelAsync([]Source{src}) // slskd may have taken it
	}
}

// sideArrived makes an alternate the source in use once its own partial file
// has grown past what it was when asked; the source in use and the other
// alternates are cancelled. It reports whether the play moved.
func (s *Server) sideArrived(user string, f library.File, src Source) bool {
	s.mu.Lock()
	p := s.state(user, f)
	if len(p.sides) == 0 || p.sources[p.idx] != src {
		s.mu.Unlock()
		return false
	}
	sides := append([]side{}, p.sides...)
	srcs := append([]Source{}, p.sources...)
	s.mu.Unlock()
	win := -1
	for _, sd := range sides {
		if size := s.partialSize(srcs[sd.idx]); size > 0 && size > sd.base {
			win = sd.idx
			break
		}
	}
	if win < 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p = s.state(user, f)
	if p.sources[p.idx] != src {
		return false
	}
	k := -1
	for j, sd := range p.sides {
		if sd.idx == win {
			k = j
		}
	}
	if k < 0 {
		return false
	}
	now := s.clock()
	w := p.sides[k]
	p.sides = append(p.sides[:k:k], p.sides[k+1:]...)
	s.dropSides(p) // the other alternates
	if p.bad == nil {
		p.bad = map[string]time.Time{}
	}
	if p.tried == nil {
		p.tried = map[string]bool{}
	}
	p.bad[src.User], p.tried[src.User] = now, true // it lost a race: not dead
	if p.lost == nil {
		p.lost = map[string]bool{}
	}
	p.lost[src.User] = true
	s.takeSide(p, w, now)
	s.cancelAsync([]Source{src})
	log.Printf("slsksource: %s: %s delivered first; %s is cancelled", path.Base(f.Path), p.sources[p.idx].User, src.User)
	return true
}

// rescue runs the rescue search; a panic in it is an error like any other, so
// that requests waiting on the search are always released.
func (s *Server) rescue(ctx context.Context, f library.File) (found []Source, err error) {
	defer func() {
		if r := recover(); r != nil {
			found, err = nil, fmt.Errorf("the rescue search panicked: %v", r)
		}
	}()
	return s.Rescue(ctx, f)
}

// failure is why the last attempt for the file ended with no source left.
func (s *Server) failure(user string, f library.File) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state(user, f).failed
}

var mimeByExt = map[string]string{
	".flac": "audio/flac", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".alac": "audio/mp4", ".ogg": "audio/ogg",
	".opus": "audio/opus", ".wav": "audio/wav", ".aiff": "audio/aiff", ".aif": "audio/aiff", ".ape": "audio/x-ape", ".wv": "audio/x-wavpack",
	".aac": "audio/aac", ".dsf": "audio/x-dsf", ".dff": "audio/x-dff", ".tta": "audio/x-tta", ".tak": "audio/x-tak",
}

type rangeKind int

const (
	rangeIgnore  rangeKind = iota // no usable Range header: serve the whole file
	rangePartial                  // one satisfiable range
	rangeRefused                  // one valid range outside the file: 416
)

// rangeFor reads a Range header against size (RFC 9110 14.2). Headers a server
// may ignore (another unit, several ranges, bad syntax) are rangeIgnore; one
// well-formed range the file cannot satisfy is rangeRefused. For rangePartial,
// 0 <= start <= end < size.
func rangeFor(h string, size int64) (start, end int64, kind rangeKind) {
	unit, spec, found := strings.Cut(strings.TrimSpace(h), "=")
	if !found || !strings.EqualFold(strings.TrimSpace(unit), "bytes") || strings.Contains(spec, ",") {
		return 0, 0, rangeIgnore
	}
	a, b, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, rangeIgnore
	}
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	// num reads a position of digits only; one too big for int64 is the
	// largest, which is beyond any file all the same.
	num := func(v string) (int64, bool) {
		if v == "" {
			return 0, false
		}
		for _, c := range v {
			if c < '0' || c > '9' {
				return 0, false
			}
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if errors.Is(err, strconv.ErrRange) {
			return math.MaxInt64, true
		}
		return n, err == nil
	}
	switch {
	case a == "" && b != "": // the last n bytes
		n, ok := num(b)
		if !ok {
			return 0, 0, rangeIgnore
		}
		if n == 0 || size <= 0 {
			return 0, 0, rangeRefused
		}
		n = min(n, size)
		return size - n, size - 1, rangePartial
	case a != "":
		st, ok := num(a)
		if !ok {
			return 0, 0, rangeIgnore
		}
		en := int64(-1)
		if b != "" {
			if en, ok = num(b); !ok || en < st {
				return 0, 0, rangeIgnore
			}
		}
		if st >= size {
			return 0, 0, rangeRefused
		}
		if en < 0 || en >= size {
			en = size - 1
		}
		return st, en, rangePartial
	}
	return 0, 0, rangeIgnore
}

// Attempt answers one request for f like Play, except that when nothing could
// be sent (the download could not be started, or no byte arrived) it writes
// no response and returns answered false with the reason, so the caller may
// answer with another copy of the song instead.
func (s *Server) Attempt(w http.ResponseWriter, r *http.Request, user string, f library.File) (answered bool, err error) {
	ext := strings.ToLower(path.Ext(f.Path))
	w.Header().Del("Content-Type") // an earlier attempt's, for another format
	if m := mimeByExt[ext]; m != "" {
		w.Header().Set("Content-Type", m)
	}
	if p, ok := s.finished(user, f); ok {
		s.clearDeadFinished(user, f)
		http.ServeFile(w, r, p)
		return true, nil
	}
	bctx := r.Context()
	if h := r.Header.Get("Range"); h != "" && f.Size > 0 {
		if st, _, kind := rangeFor(h, f.Size); kind == rangePartial && st > 0 {
			bctx = WithoutBudget(bctx) // a read from the middle of the file is no press
		}
	}
	if left, ok := BudgetLeft(bctx); ok && left < s.hopMargin() {
		// An earlier copy of this press used the budget up: no first byte can
		// be waited for any more, so no copy is started with a sliver of time.
		log.Printf("slsksource: %s: no time left for another copy", path.Base(f.Path))
		return false, errors.New("no time left in the press budget to start another copy")
	}
	sctx, stop := context.WithTimeout(r.Context(), s.openLimitIn(bctx))
	err = s.Start(sctx, user, f)
	stop()
	if err != nil {
		var cool *CoolingError
		if !errors.As(err, &cool) { // the cool-down was logged when it began
			log.Printf("slsksource: play: start: %v", err)
		}
		return false, fmt.Errorf("the download could not be started: %w", err)
	}
	size := s.sizeNow(r.Context(), user, f)
	start, end := int64(0), size-1
	status := http.StatusOK
	if h := r.Header.Get("Range"); h != "" {
		st, en, kind := rangeFor(h, size)
		switch kind {
		case rangeRefused:
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			return true, nil
		case rangePartial:
			if size != f.Size && st > 0 {
				// Ether seeks by the size it was told; the copy has another.
				return false, fmt.Errorf("the file is %d bytes, not the %d announced: a seek into it cannot be answered", size, f.Size)
			}
			start, end, status = st, en, http.StatusPartialContent
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
		}
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(end-start+1, 10))
	if r.Method == http.MethodHead {
		w.WriteHeader(status)
		return true, nil
	}
	wrote := false
	err = s.copyGrowing(r.Context(), user, f, start, end, func(b []byte) error {
		if !wrote {
			w.WriteHeader(status)
			wrote = true
		}
		_, werr := w.Write(b)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		return werr
	})
	if err != nil && !errors.Is(err, context.Canceled) && r.Context().Err() == nil && !listenerLeft(err) {
		log.Printf("slsksource: play %s: %v", path.Base(f.Path), err)
	}
	if err != nil && !wrote {
		w.Header().Del("Content-Length")
		w.Header().Del("Content-Range")
		w.Header().Del("Accept-Ranges")
		return false, errors.New("the file did not arrive")
	}
	return true, err
}

// Users are the users f has been or may be asked from in its play: the first
// and every other with the very same file.
func (s *Server) Users(user string, f library.File) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, src := range s.state(user, f).sources {
		out = append(out, src.User)
	}
	return out
}

// Play serves one file of a release, finished or still arriving.
func (s *Server) Play(w http.ResponseWriter, r *http.Request, user string, f library.File) {
	if answered, err := s.Attempt(w, r, user, f); !answered {
		http.Error(w, err.Error(), http.StatusBadGateway)
	}
}

// listenerLeft is whether err is just the listener's connection going away.
func listenerLeft(err error) bool {
	if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrAbortHandler) {
		return true
	}
	m := err.Error()
	return strings.Contains(m, "stream closed") || strings.Contains(m, "broken pipe") || strings.Contains(m, "connection reset")
}

// copyGrowing sends bytes start..end of the file to out, reading a finished
// copy when there is one and the arriving one otherwise, and waiting for bytes
// that have not arrived. A source that delivers nothing in FirstByte, or whose
// transfer slskd ends without success, is dropped for the next user with the
// same file (same size, so the bytes line up). It fails when no source is
// left or nothing new arrives for Stall.
func (s *Server) copyGrowing(ctx context.Context, user string, f library.File, start, end int64, out func([]byte) error) error {
	pos := start
	if start > 0 {
		// A read from the middle of the file is not a press: the budget bounds
		// the first bytes of a press only.
		ctx = WithoutBudget(ctx)
	}
	sent := false
	counted := false // this attempt has been shown to deliver: the failures are forgotten
	buf := make([]byte, 128<<10)
	begin := time.Now()
	// The first byte is waited for until OpenLimit, or the press's budget if that ends first.
	limitAt := begin.Add(s.openLimit())
	if end, ok := budgetEnd(ctx); ok && end.Before(limitAt) {
		limitAt = end
	}
	lastProgress := begin
	lastCheck := time.Time{}
	// The bytes slskd last reported for sawFrom's transfer, as this reader saw
	// them: the count rising between two looks is this attempt delivering.
	sawFrom, sawBytes := "", int64(-1)
	var lastSrc Source
	for pos <= end {
		if err := ctx.Err(); err != nil {
			return err
		}
		src, asking, none, unsure, base := s.attempt(user, f)
		if src != lastSrc {
			// The play has moved to another source: what this request last
			// read came from the one before, and says nothing about this one.
			lastSrc, lastProgress = src, time.Now()
		}
		p, complete := s.finished(user, f)
		if !complete {
			p, _ = s.partial(src.User, src.File)
			if p == "" {
				// slskd may have moved the finished file between the two
				// looks: the move is one rename, so with the partial gone
				// the finished file is there. Every exit below (OpenLimit,
				// Stall, FirstByte) then sees it.
				p, complete = s.finished(user, f)
			}
		}
		// When src's arriving file last changed, as seen by any request.
		var grown time.Time
		if p != "" && !complete {
			if st, err := os.Stat(p); err == nil {
				grown = s.growth(user, f, src, st.Size())
			}
		}
		if !counted && (complete || !asking && grew(p, base)) {
			counted = true
			s.succeeded(user, f)
		}
		n := 0
		if p != "" {
			if fh, err := os.Open(p); err == nil {
				want := int64(len(buf))
				if rest := end - pos + 1; rest < want {
					want = rest
				}
				n, _ = fh.ReadAt(buf[:want], pos)
				fh.Close()
			}
		}
		if n > 0 {
			if err := out(buf[:n]); err != nil {
				return err
			}
			if !sent {
				// The press has delivered: from now on no budget applies, and a
				// source failing mid-file recovers as it always did.
				sent, ctx = true, WithoutBudget(ctx)
			}
			pos += int64(n)
			lastProgress = time.Now()
			continue
		}
		if complete {
			return io.ErrUnexpectedEOF
		}
		if why := s.failure(user, f); why != "" {
			return errors.New(why) // no source is left; nothing to wait for
		}
		if asking {
			// slskd has not answered for this source yet: its records are an
			// earlier attempt's, and nothing can have arrived. Wait for it,
			// within the time an open may take.
			if pos == start && time.Now().After(limitAt) {
				return fmt.Errorf("slskd did not answer in %s", s.openLimit())
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(s.poll()):
			}
			continue
		}
		if none {
			// Nothing is under way: the request that asked slskd failed on
			// slskd's side, or the play has just moved to another source.
			// There is nobody to blame; ask (again), and answer as it goes.
			if err := s.Start(ctx, user, f); err != nil {
				return err
			}
			if pos == start && time.Now().After(limitAt) {
				return fmt.Errorf("no download could be started in %s", s.openLimit())
			}
			select { // never spin, whatever moves the play meanwhile
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(s.poll()):
			}
			continue
		}
		if unsure {
			// slskd never answered for this attempt, so neither its records
			// nor the clock may fail the user from here. Start settles it,
			// from slskd's record, once it is due; until then, wait.
			if time.Since(lastCheck) > time.Second {
				lastCheck = time.Now()
				if err := s.Start(ctx, user, f); err != nil {
					return err
				}
			}
			if time.Now().After(limitAt) && time.Since(lastProgress) > s.openLimit() {
				return fmt.Errorf("slskd has not confirmed the download in %s", s.openLimit())
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(s.poll()):
			}
			continue
		}
		if p == "" && s.AltParallel > 1 {
			// Nothing of the source in use is on disk: an alternate asked
			// meanwhile may have delivered, or is due to be asked.
			if s.sideArrived(user, f, src) {
				continue
			}
			s.startSide(ctx, user, f, src)
		}
		if pos == start && time.Now().After(limitAt) {
			why := fmt.Sprintf("no byte arrived in %s", s.openLimit())
			if size := s.partialSize(src); size > 0 && time.Since(s.growth(user, f, src, size)) < s.stall() {
				// The user has delivered, and not long ago: this request
				// waits ahead of the download (a seek), or the user pauses.
				// It is given up on only after Stall without growth, like
				// for a request that is playing. Nobody is blamed here.
				return fmt.Errorf("bytes %d on have not arrived in %s", pos, s.openLimit())
			}
			if s.clock().Sub(s.startedAt(user, f)) < s.firstByteIn(ctx, s.startedAt(user, f)) {
				// This source was asked only a moment ago, after others
				// failed: the request has run out of time, the source has not.
				return errors.New(why)
			}
			if _, done := s.finished(user, f); done {
				continue // the partial went because slskd moved the finished file
			}
			// The source counts as tried, like any other failure: it is not
			// asked again in this pass, and the file cools when none is left.
			s.next(ctx, user, f, src, why)
			return errors.New(why)
		}
		// With bytes on disk the silence is the file's, not this request's:
		// a request that has only just come and read them proves nothing.
		silent := lastProgress
		if !grown.IsZero() {
			silent = grown
		}
		if time.Since(silent) > s.stall() {
			if _, done := s.finished(user, f); done {
				continue // finished meanwhile: nothing stalled
			}
			s.next(ctx, user, f, src, "stalled")
			return fmt.Errorf("no new bytes for %s", s.stall())
		}
		// Is this source any use? slskd may have ended the transfer, or the
		// user may have us in a queue with nothing on disk yet.
		why := ""
		if time.Since(lastCheck) > time.Second {
			lastCheck = time.Now()
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			tr, ok, err := s.Daemon().Transfer(cctx, src.User, src.File.Remote)
			cancel()
			if err == nil && ok {
				s.note(user, f, src.User, tr.BytesTransferred)
				s.learnSize(src.User, src.File, tr)
				if tr.Done() && !tr.Succeeded() {
					why = endedPrefix + tr.State
				} else if inProgress(tr) {
					if !counted && sawFrom == src.User && sawBytes >= 0 && tr.BytesTransferred > sawBytes {
						counted = true
						s.succeeded(user, f)
					}
					sawFrom, sawBytes = src.User, tr.BytesTransferred
				}
			}
		}
		if fbWait := s.firstByteIn(ctx, s.startedAt(user, f)); why == "" && p == "" && s.clock().Sub(s.startedAt(user, f)) > fbWait {
			// Look again: slskd's answer above may have taken a while, and
			// the first byte may have landed meanwhile.
			if now, _ := s.partial(src.User, src.File); now != "" {
				continue
			}
			// The partial may have gone because slskd has just moved the
			// finished file: partial first, then finished, as the move is
			// one rename.
			if _, done := s.finished(user, f); done {
				continue
			}
			why = fmt.Sprintf("nothing arrived in %s", fbWait.Round(time.Millisecond))
		}
		if why != "" {
			if !s.next(ctx, user, f, src, why) {
				return errors.New(why)
			}
			if err := s.Start(ctx, user, f); err != nil {
				return err
			}
			lastProgress = time.Now()
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.poll()):
		}
	}
	return nil
}

// startedAt is when slskd was asked for the source in use.
func (s *Server) startedAt(user string, f library.File) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.state(user, f)
	if p.started.IsZero() {
		return s.clock()
	}
	return p.started
}
