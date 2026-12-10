package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	sdk "github.com/braedonsaunders/ether/sdk/go"
	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/serve"
)

// A song must play. When the file Ether asked for cannot be had (its
// uploaders refuse, are gone, send nothing or stop part way), a request that
// starts at the first byte is answered with another copy of the same song:
// any user, any format, any size. The choice is remembered, so the requests
// that follow for the same file are answered from the same copy. One answer
// never carries bytes of two copies.
//
// A listener that already holds the first part of the old copy must not be
// given the rest of another one. Requests carry no listener identity, so the
// rule is bounded: when the copy that was replaced had sent body bytes within
// subSent before the move, a request that does not start at the first byte
// and arrives within subGuard after the move is refused (502); the listener
// then restarts from the first byte and gets the new copy whole. Outside
// that window, or when the replaced copy had sent nothing, a later part is
// served from the new copy (seeking inside a substituted song keeps working).

// songPlayer is the part of serve.Server that fallback uses.
type songPlayer interface {
	Attempt(w http.ResponseWriter, r *http.Request, user string, f library.File) (bool, error)
	Cooling(user string, f library.File) (string, bool)
	Users(user string, f library.File) []string
}

// deadChecker is what serve.Server offers beyond songPlayer: whether a user's
// copy of a file is remembered as sending nothing.
type deadChecker interface {
	Dead(user string, f library.File) bool
}

// finishedChecker is what serve.Server offers for "the file itself is complete
// on disk".
type finishedChecker interface {
	Finished(user string, f library.File) bool
}

// budgeter is what serve.Server offers for the press's total time budget (see
// serve/budget.go). A player without it is not bounded by one.
type softChecker interface {
	CoolingSoft(user string, f library.File) bool
}

// quickCooler is Cooling without the blocking look at slskd's records, for the
// open route.
type quickCooler interface {
	CoolingQuick(user string, f library.File) (string, bool)
}

type budgeter interface {
	PressBudget() time.Duration
	SearchTime(ctx context.Context, want time.Duration) (time.Duration, bool)
}

type fallback struct {
	player songPlayer
	// find lists other copies of the song in f, a file of the release named
	// release (its name says who the artist is), best first, leaving out the
	// users skip names.
	find func(ctx context.Context, release string, f library.File, skip func(user string) bool) ([]library.Copy, error)
	now  func() time.Time
	// budget replaces pressDeadline when set (tests).
	budget time.Duration

	mu   sync.Mutex
	subs map[string]*substitute
}

const (
	// subKeep is how long a chosen copy stands in for a file.
	subKeep = 6 * time.Hour
	// subPin is how long a chosen copy answers for the file before the file
	// itself is tried again: a failure may have been passing (a queued or
	// slow peer), and a substitute may be of a lower format.
	subPin = 5 * time.Minute
	// subNone is how long "there is no other copy" is believed.
	subNone = 2 * time.Minute
	// subTries is how many other copies one request may move through.
	subTries = 2
	// subFind bounds the search for another copy.
	subFind = 8 * time.Second
	// subNoneErr is how long a failed search (busy, timed out, slskd
	// unreachable) is believed to mean "there is no other copy".
	subNoneErr = 15 * time.Second
	// subGuard is how long after a move a request for a later part of the
	// file is refused, when the replaced copy had sent bytes.
	subGuard = 30 * time.Second
	// subSent is how recently before the move the replaced copy must have
	// sent bytes for that refusal to apply.
	subSent = 2 * time.Minute
	// pressDeadline is the one deadline of a press from the first byte: every
	// attempt and every search for another copy shares it, so the answer
	// starts before Ether's open budget (about 30 s) is spent. It ends once
	// body bytes flow: a song being sent is not cut.
	pressDeadline = 26 * time.Second
)

type deadlineKey struct{}

// playDeadline is the time a press must start answering by, if it has one.
func playDeadline(ctx context.Context) (time.Time, bool) {
	d, ok := ctx.Value(deadlineKey{}).(time.Time)
	return d, ok
}

type substitute struct {
	mu    sync.Mutex // held while another copy is being looked for
	user  string     // the copy in use ("" while it is the file itself)
	file  library.File
	tried map[string]bool
	none  time.Time     // when no other copy was found (or the search failed)
	noneT time.Duration // how long none is believed
	used  time.Time
	busy  int // requests holding the entry (guarded by fb.mu)

	sent     time.Time // when a copy last sent body bytes to a listener
	replaced time.Time // sent as it was when the substitute was chosen
	switched time.Time // when the substitute was chosen
}

// hopeless is whether "no other copy" is still believed. fb.mu is held.
func (e *substitute) hopeless(now time.Time) bool {
	return !e.none.IsZero() && now.Sub(e.none) < e.noneT
}

func (fb *fallback) playFor() time.Duration {
	if fb.budget > 0 {
		return fb.budget
	}
	return pressDeadline
}

func (fb *fallback) clock() time.Time {
	if fb.now != nil {
		return fb.now()
	}
	return time.Now()
}

func (fb *fallback) entry(user string, f library.File) *substitute {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	now := fb.clock()
	if fb.subs == nil {
		fb.subs = map[string]*substitute{}
	}
	for k, v := range fb.subs {
		if now.Sub(v.used) <= subKeep || v.busy > 0 {
			continue
		}
		// Not one in use: a search holds e.mu.
		if v.mu.TryLock() {
			v.mu.Unlock()
			delete(fb.subs, k)
		}
	}
	key := user + "\x00" + f.Remote
	e := fb.subs[key]
	if e == nil {
		e = &substitute{tried: map[string]bool{user: true}}
		fb.subs[key] = e
	}
	e.used = now
	return e
}

// current is the copy that answers for f now: f itself, or the one chosen.
func (fb *fallback) current(user string, f library.File) (string, library.File) {
	e := fb.entry(user, f)
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if e.user != "" {
		return e.user, e.file
	}
	return user, f
}

// next moves f on from the copy that just failed (failedUser's) to another,
// looking for one if need be. ok is false when there is none.
func (fb *fallback) next(ctx context.Context, user, release string, f library.File, failedUser string, failedFile library.File) (string, library.File, bool) {
	e := fb.entry(user, f)
	e.mu.Lock()
	defer e.mu.Unlock()
	if ctx.Err() != nil {
		return "", library.File{}, false // the listener has left
	}
	fb.mu.Lock()
	if cu, cf := e.user, e.file; cu != "" && (cu != failedUser || cf.Remote != failedFile.Remote) {
		fb.mu.Unlock()
		return cu, cf, true // another request has moved it on meanwhile
	}
	e.tried[failedUser] = true
	// Nor anybody the failed copy's own play has asked or may ask: the very
	// same file must not be asked of a user twice.
	fb.mu.Unlock()
	asked := fb.player.Users(failedUser, failedFile)
	fb.mu.Lock()
	for _, u := range asked {
		e.tried[u] = true
	}
	recently := e.hopeless(fb.clock())
	skip := map[string]bool{}
	for u := range e.tried {
		skip[u] = true
	}
	fb.mu.Unlock()
	if recently {
		return "", library.File{}, false
	}
	// The search is not the listener's to cut short: what it finds serves
	// the next request too.
	findFor := subFind
	if dl, ok := playDeadline(ctx); ok {
		left := time.Until(dl)
		if left <= 0 {
			log.Printf("slsksource: %s: the press has no time left for another copy; no search", path.Base(f.Path))
			return "", library.File{}, false
		}
		findFor = min(findFor, left)
	}
	if b, ok := fb.player.(budgeter); ok {
		d, fits := b.SearchTime(ctx, findFor)
		if !fits {
			log.Printf("slsksource: %s: no time left for another copy; no search", path.Base(f.Path))
			return "", library.File{}, false
		}
		findFor = d
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), findFor)
	copies, err := fb.find(fctx, release, f, func(u string) bool { return skip[u] })
	cancel()
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if err != nil {
		// A failed search says little (busy, timed out, slskd away): believed
		// only briefly.
		e.none, e.noneT = fb.clock(), subNoneErr
		log.Printf("slsksource: %s: looking for another copy: %v", path.Base(f.Path), err)
		return "", library.File{}, false
	}
	if len(copies) == 0 {
		e.none, e.noneT = fb.clock(), subNone
		log.Printf("slsksource: %s: no other copy of the song was found", path.Base(f.Path))
		return "", library.File{}, false
	}
	// A copy remembered as sending nothing for that very file is not chosen;
	// the same peer's other files are not affected.
	var live []library.Copy
	for _, c := range copies {
		if dc, ok := fb.player.(deadChecker); ok && dc.Dead(c.User, c.File) {
			continue
		}
		live = append(live, c)
	}
	if len(live) == 0 {
		e.none, e.noneT = fb.clock(), subNone
		log.Printf("slsksource: %s: every other copy of the song is known to send nothing", path.Base(f.Path))
		return "", library.File{}, false
	}
	c := live[0]
	e.user, e.file = c.User, c.File
	e.switched, e.replaced = fb.clock(), e.sent
	e.none = time.Time{} // an earlier "none" says nothing of the copies after this one
	log.Printf("slsksource: %s cannot be had from %s; playing another copy instead: %s from %s (%d bytes)",
		path.Base(f.Path), failedUser, path.Base(strings.ReplaceAll(c.File.Remote, `\`, "/")), c.User, c.File.Size)
	return c.User, c.File, true
}

// settled is the copy that answers for f now, after going back to the file
// itself when the copy that stood in has failed too and the file may be had
// again.
func (fb *fallback) settled(user string, f library.File, mayMove, quick bool) (string, library.File) {
	cu, cf := fb.current(user, f)
	if cu != user || cf.Remote != f.Remote {
		if mayMove && fb.pinOver(user, f) {
			// The file itself arrived whole, or the substitute has stood in
			// long enough: ask for the file itself again.
			return fb.release(user, f)
		}
		if _, dead := fb.cooling(cu, cf, quick); dead {
			if _, still := fb.cooling(user, f, quick); !still {
				return fb.back(user, f, cu, cf)
			}
		}
	}
	return cu, cf
}

// cooling is Cooling; quick leaves the look at slskd's records to the
// background when the player can.
func (fb *fallback) cooling(user string, f library.File, quick bool) (string, bool) {
	if qc, ok := fb.player.(quickCooler); ok && quick {
		return qc.CoolingQuick(user, f)
	}
	return fb.player.Cooling(user, f)
}

// pinOver is whether the substitute for f should stop standing in: the file
// is complete on disk, or the pin has run out.
func (fb *fallback) pinOver(user string, f library.File) bool {
	if fc, ok := fb.player.(finishedChecker); ok && fc.Finished(user, f) {
		return true
	}
	e := fb.entry(user, f)
	fb.mu.Lock()
	defer fb.mu.Unlock()
	return !e.switched.IsZero() && fb.clock().Sub(e.switched) >= subPin
}

// release makes f answer for itself again and forgets the failures that led
// to the substitute (unlike back, which keeps the dead copy as tried).
func (fb *fallback) release(user string, f library.File) (string, library.File) {
	e := fb.entry(user, f)
	if !e.mu.TryLock() {
		return fb.current(user, f)
	}
	defer e.mu.Unlock()
	fb.mu.Lock()
	defer fb.mu.Unlock()
	e.user, e.file = "", library.File{}
	e.tried = map[string]bool{user: true}
	e.none, e.switched, e.replaced = time.Time{}, time.Time{}, time.Time{}
	return user, f
}

// back makes f answer for itself again, if the entry still names the dead
// copy (dead, dfile). It returns the copy that answers for f afterwards. A
// search holds e.mu for seconds: an open does not wait for it, the entry is
// left alone then.
func (fb *fallback) back(user string, f library.File, dead string, dfile library.File) (string, library.File) {
	e := fb.entry(user, f)
	if !e.mu.TryLock() {
		return fb.current(user, f)
	}
	defer e.mu.Unlock()
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if e.user == dead && e.file.Remote == dfile.Remote {
		// Back at the file itself: users that failed before the dead copy
		// may be tried again later; the dead one stays out.
		e.tried = map[string]bool{user: true, dead: true}
		e.none = time.Time{}
		e.user, e.file = "", library.File{}
	}
	if e.user != "" {
		return e.user, e.file
	}
	return user, f
}

// held is whether a request for a later part of f must be refused because
// the listener may hold the start of the copy that was replaced.
func (fb *fallback) held(user string, f library.File) bool {
	e := fb.entry(user, f)
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if e.user == "" || e.replaced.IsZero() || e.switched.IsZero() {
		return false
	}
	return fb.clock().Sub(e.switched) < subGuard && e.switched.Sub(e.replaced) <= subSent
}

// sentWriter notes on the entry when body bytes of a song go out to a
// listener, as they go: a move made while an answer is still being written
// must know of the bytes already sent. Refusals (416, 502) are not a song's
// bytes.
type sentWriter struct {
	http.ResponseWriter
	fb     *fallback
	e      *substitute
	status int
	last   time.Time
	// onBytes runs when the first body bytes go out.
	onBytes func()
}

func (s *sentWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *sentWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	if len(b) > 0 && (s.status == http.StatusOK || s.status == http.StatusPartialContent) {
		if s.onBytes != nil {
			s.onBytes()
		}
		// Once a second is often enough for windows counted in seconds.
		if now := s.fb.clock(); s.last.IsZero() || now.Sub(s.last) >= time.Second {
			s.last = now
			s.fb.mu.Lock()
			s.e.sent = now
			s.fb.mu.Unlock()
		}
	}
	return s.ResponseWriter.Write(b)
}

func (s *sentWriter) Flush() {
	if fl, ok := s.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (s *sentWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// fromStart is whether the request asks for the file from its first byte.
func fromStart(r *http.Request) bool {
	h := strings.TrimSpace(r.Header.Get("Range"))
	return h == "" || strings.HasPrefix(strings.ReplaceAll(h, " ", ""), "bytes=0-")
}

// Play answers a request for f, with another copy of the song when f itself
// cannot be had and nothing of it has been sent.
func (fb *fallback) Play(w http.ResponseWriter, r *http.Request, user, release string, f library.File) {
	hold := fb.entry(user, f)
	fb.mu.Lock()
	hold.busy++
	fb.mu.Unlock()
	defer func() {
		fb.mu.Lock()
		hold.busy--
		fb.mu.Unlock()
	}()
	cu, cf := fb.settled(user, f, fromStart(r), false)
	if !fromStart(r) && fb.held(user, f) {
		http.Error(w, "the song has just moved to another copy; start it again from the first byte", http.StatusBadGateway)
		return
	}
	if !fromStart(r) && cf.Size != f.Size && (cu != user || cf.Remote != f.Remote) {
		// Ether seeks by the size it was told. A substitute of another size
		// cannot answer that: the file itself is used, else the request fails.
		if _, cooling := fb.player.Cooling(user, f); cooling {
			http.Error(w, "the song is playing from another copy of a different size; start it again from the first byte", http.StatusBadGateway)
			return
		}
		cu, cf = user, f
	}
	// One budget for the whole press: every copy and every search draws on it.
	ctx := r.Context()
	if b, ok := fb.player.(budgeter); ok && fromStart(r) {
		// Only a press from byte 0 has a budget; a read from the middle of
		// the file waits as it always did.
		ctx = serve.WithBudget(ctx, b.PressBudget())
	}
	var deadline time.Time
	if fromStart(r) {
		deadline = time.Now().Add(fb.playFor())
		ctx = context.WithValue(ctx, deadlineKey{}, deadline)
	}
	r = r.WithContext(ctx)
	for n := 0; ; n++ {
		sw := &sentWriter{ResponseWriter: w, fb: fb, e: hold}
		var answered bool
		var err error
		if deadline.IsZero() {
			answered, err = fb.player.Attempt(sw, r, cu, cf)
		} else {
			// The attempt is cut when the deadline passes, until it sends the
			// first body bytes: from then on it is a song being sent.
			actx, cancel := context.WithCancel(ctx)
			timer := time.AfterFunc(time.Until(deadline), cancel)
			sw.onBytes = func() { timer.Stop() }
			answered, err = fb.player.Attempt(sw, r.WithContext(actx), cu, cf)
			timer.Stop()
			cancel()
		}
		if answered {
			return
		}
		if err == nil {
			err = errors.New("the song could not be had")
		}
		// Only a copy that has been given up on is replaced: one that is
		// merely slow, or that slskd could not be asked for just now, is not.
		_, dead := fb.player.Cooling(cu, cf)
		if n >= subTries || ctx.Err() != nil || !fromStart(r) || !dead || time.Now().After(deadline) {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		nu, nf, ok := fb.next(ctx, user, release, f, cu, cf)
		if !ok {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		cu, cf = nu, nf
	}
}

// Unavailable is whether opening f is pointless right now: the copy in use
// is cooling and no other can take its place. Otherwise the copy to start is
// returned.
func (fb *fallback) Unavailable(user string, f library.File) (cu string, cf library.File, reason string, unavailable bool) {
	cu, cf = fb.settled(user, f, true, true)
	reason, cooling := fb.cooling(cu, cf, true)
	if !cooling {
		return cu, cf, "", false
	}
	e := fb.entry(user, f)
	fb.mu.Lock()
	hopeless := e.hopeless(fb.clock())
	fb.mu.Unlock()
	if hopeless {
		return cu, cf, reason, true
	}
	return cu, cf, "", false // the play will look for another copy
}

// OpenRefusal is Unavailable for the open route: the copy to start, and a route
// error when opening is pointless. It is 410 "gone" only when every known
// source of the file is dead (the cool-down answers only then) and a search
// really ran and found no other copy (an empty or all-dead answer). A search
// that failed or was skipped (busy, timed out, slskd unreachable, no time left
// in the budget, no title to search for), or a pass in which slskd refused a
// request (HTTP 5xx), says little: that stays the old 502, which Ether does not remember as a refusal. One log line per refusal.
func (fb *fallback) OpenRefusal(user string, f library.File) (string, library.File, error) {
	cu, cf, reason, unavailable := fb.Unavailable(user, f)
	if !unavailable {
		return cu, cf, nil
	}
	e := fb.entry(user, f)
	fb.mu.Lock()
	gone := e.noneT == subNone
	fb.mu.Unlock()
	if sc, ok := fb.player.(softChecker); ok && sc.CoolingSoft(cu, cf) {
		gone = false // slskd's own trouble (a refused request) is no proof that the peers are dead
	}
	if !gone {
		return cu, cf, sdk.NewRouteError(http.StatusBadGateway, "source_unavailable", fmt.Sprintf("%s is not available right now: %s", f.Path, reason))
	}
	log.Printf("slsksource: open %s: gone (%s); every source of the file is dead and no other copy is known", path.Base(f.Path), reason)
	return cu, cf, sdk.NewRouteError(http.StatusGone, "gone", fmt.Sprintf("%s is not available: %s", f.Path, reason))
}
