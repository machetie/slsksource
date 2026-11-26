// Package search answers Ether's category searches from Soulseek. A search
// there takes seconds and Ether waits about three for the route, so the first
// answer is whatever has been collected by then (FirstAnswer) while the
// search runs on in the background; the same query asked again within the
// cache time is answered from the same growing result and never starts a
// second Soulseek search.
package search

import (
	"context"
	"errors"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/machetie/slsksource/internal/library"
	"github.com/machetie/slsksource/internal/slskd"
)

// Defaults of the timing and budget settings.
const (
	DefaultFirstAnswer = 2500 * time.Millisecond
	DefaultWait        = 6 * time.Second
	DefaultQuiet       = 5 * time.Second
	DefaultFresh       = 2 * time.Minute
	DefaultBudget      = 24
	DefaultWindow      = 220 * time.Second
)

// Daemon is what search needs from slskd.
type Daemon interface {
	Search(ctx context.Context, text string, quiet time.Duration, responseLimit int) ([]slskd.Response, error)
}

type Searcher struct {
	Daemon       func() (Daemon, bool)
	Store        *library.Store
	LosslessOnly func() bool
	MaxResults   func() int
	// FirstAnswer is how long a request waits for the search before it answers
	// with what has been collected (0: 2.5 s; Ether waits about 3 s).
	FirstAnswer time.Duration
	// Wait bounds one Soulseek search, which goes on after the first answer
	// (0: 6 s).
	Wait time.Duration
	// Quiet is how long slskd waits without a new response before it calls
	// the search complete (0: 5 s).
	Quiet time.Duration
	// Fresh is how long the result of a query is kept and reused (0: 2 min).
	Fresh time.Duration
	Now   func() time.Time

	// Budget is how many Soulseek searches may start within Window (0: 24 in
	// 220 s). The Soulseek server bans an account that searches too often,
	// for a long while and without saying so. Only searches that reach slskd
	// count; a repeat answered from the cache is free.
	Budget int
	Window time.Duration

	mu      sync.Mutex
	entries map[string]*entry
	started []time.Time
}

// ErrTooManySearches is returned instead of an empty answer when the search
// budget is spent: an empty answer would be remembered as "nobody has it".
var ErrTooManySearches = errors.New("too many Soulseek searches in a short while; try again in a few minutes")

// take reserves up to want searches from the budget and reports how many it got.
func (s *Searcher) take(want int) int {
	budget, window := s.Budget, s.Window
	if budget <= 0 {
		budget = DefaultBudget
	}
	if window <= 0 {
		window = DefaultWindow
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.started[:0]
	for _, t := range s.started {
		if now.Sub(t) < window {
			kept = append(kept, t)
		}
	}
	s.started = kept
	got := min(want, budget-len(s.started))
	if got < 0 {
		got = 0
	}
	for i := 0; i < got; i++ {
		s.started = append(s.started, now)
	}
	return got
}

// refund gives back a search that never reached Soulseek.
func (s *Searcher) refund() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.started); n > 0 {
		s.started = s.started[:n-1]
	}
}

// entry is the result of one query: it grows while its searches finish.
type entry struct {
	at   time.Time
	done chan struct{}

	mu       sync.Mutex
	results  [][]slskd.Response
	errs     []error
	releases []library.Release
	err      error
	finished bool
}

func (e *entry) snapshot() []library.Release {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.releases
}

func (s *Searcher) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Background purposes do not reach Soulseek: only someone about to play, or
// looking at a title, is worth a search on other people's machines.
func worthSearching(purpose string) bool {
	switch purpose {
	case "", "playback", "detail", "interactive":
		return true
	}
	return false
}

// Normalize is the query as Soulseek matches it: words, lower case.
func Normalize(q string) string { return library.Normalize(q) }

// Words that say which edition a release is, not what it is called.
var editionWords = map[string]bool{
	"remix": true, "remixes": true, "remixed": true, "remaster": true, "remastered": true, "deluxe": true,
	"edition": true, "version": true, "expanded": true, "anniversary": true, "bonus": true, "single": true,
	"ep": true, "explicit": true, "clean": true, "reissue": true, "special": true, "super": true,
}

var (
	bracketed = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]|\{[^}]*\}`)
	credit    = regexp.MustCompile(`(?i)(^|\s)(feat\.?|ft\.?|featuring|w/)(\s|$).*$`)
)

// wide is a normalized query without repeated words and edition words; "" when
// that leaves fewer than two words or changes nothing.
func wide(norm string) string {
	seen := map[string]bool{}
	var kept []string
	for _, w := range strings.Fields(norm) {
		if seen[w] || editionWords[w] {
			continue
		}
		seen[w] = true
		kept = append(kept, w)
	}
	if w := strings.Join(kept, " "); len(kept) >= 2 && w != norm {
		return w
	}
	return ""
}

// withoutExtras is the query without bracketed text and without "feat.",
// "ft.", "featuring" and "w/" credits (and what follows them). A "with" credit
// is only recognised in brackets, where it goes with them: outside brackets
// it is as likely part of a title.
func withoutExtras(raw string) string {
	s := bracketed.ReplaceAllString(raw, " ")
	return credit.ReplaceAllString(s, " ")
}

// Variants is the searches to run for a query, at most three: the query
// itself, then a wider one without repeated words and edition words, then
// one without bracketed text and credits (also without edition words). A query
// with letters beyond ASCII goes out first as it was typed, only with its
// spaces cleaned: nothing is stripped or transliterated, and marks stay in
// the words. The others are plain words, lower case.
func Variants(raw string) []string {
	norm := Normalize(raw)
	if norm == "" {
		return nil
	}
	first := norm
	for _, r := range raw {
		if r > 127 && unicode.IsLetter(r) {
			first = strings.Join(strings.Fields(raw), " ")
			break
		}
	}
	out := []string{first}
	seen := map[string]bool{norm: true}
	add := func(v string) {
		n := Normalize(v)
		if n == "" || seen[n] || len(strings.Fields(n)) < 2 || len(out) >= 3 {
			return
		}
		seen[n] = true
		out = append(out, n)
	}
	add(wide(norm))
	stripped := Normalize(withoutExtras(raw))
	if w := wide(stripped); w != "" {
		add(w)
	}
	add(stripped)
	return out
}

// Releases answers one search: the releases collected within FirstAnswer, or
// all of them when the search is finished sooner. Asked again for the same
// query it answers with whatever has arrived since.
func (s *Searcher) Releases(ctx context.Context, query, purpose string) ([]library.Release, error) {
	q := Normalize(query)
	if q == "" || !worthSearching(purpose) {
		return nil, nil
	}
	fresh, first := s.Fresh, s.FirstAnswer
	if fresh <= 0 {
		fresh = DefaultFresh
	}
	if first <= 0 {
		first = DefaultFirstAnswer
	}
	s.mu.Lock()
	if s.entries == nil {
		s.entries = map[string]*entry{}
	}
	e := s.entries[q]
	if e != nil {
		e.mu.Lock()
		// A failed search is not remembered; a running one is never started twice.
		stale := e.finished && (e.err != nil || s.now().Sub(e.at) >= fresh)
		e.mu.Unlock()
		if stale {
			e = nil
		}
	}
	if e == nil {
		for k, old := range s.entries {
			old.mu.Lock()
			gone := old.finished && s.now().Sub(old.at) > 5*fresh
			old.mu.Unlock()
			if gone {
				delete(s.entries, k)
			}
		}
		e = &entry{at: s.now(), done: make(chan struct{})}
		s.entries[q] = e
		go s.run(q, query, e)
	}
	s.mu.Unlock()
	timer := time.NewTimer(first)
	defer timer.Stop()
	select {
	case <-e.done:
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.releases, e.err
	case <-timer.C:
		if got := e.snapshot(); len(got) > 0 {
			return got, nil
		}
		// Nothing yet. An empty answer would be taken as "Soulseek has nothing"
		// and remembered by Ether, so keep the request open instead: Ether stops
		// waiting, counts this source as still pending, and its next request for
		// the same query is answered from this entry.
		select {
		case <-e.done:
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.releases, e.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case <-ctx.Done():
		if got := e.snapshot(); len(got) > 0 {
			return got, nil
		}
		return nil, ctx.Err()
	}
}

// run is the search for everyone asking the query; it outlives the request
// that started it, so a caller that gave up early does not waste it. Each
// search that finishes adds to the entry's releases.
func (s *Searcher) run(q, raw string, e *entry) {
	defer close(e.done)
	wait, quiet := s.Wait, s.Quiet
	if wait <= 0 {
		// A search still running by then is stopped and answered with what it has,
		// which takes about another second.
		wait = DefaultWait
	}
	if quiet <= 0 {
		// The first answer to a search often arrives 2 to 3 s in, later through a proxy: a
		// shorter quiet period ends the search before anyone has answered.
		quiet = DefaultQuiet
	}
	d, ok := s.Daemon()
	if !ok {
		s.fail(e, errNotConfigured)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	started := time.Now()
	// The query as asked and wider ones run side by side: Soulseek matches every word against
	// a file's path, so "artist title remix" misses the folder that is just "artist - title".
	queries := Variants(raw)
	// The search as asked comes first; the others run only if the budget has room.
	if got := s.take(len(queries)); got == 0 {
		log.Printf("slsksource: search %q: not sent, the search budget is spent", q)
		s.fail(e, ErrTooManySearches)
		return
	} else if got < len(queries) {
		queries = queries[:got]
	}
	e.mu.Lock()
	e.results = make([][]slskd.Response, len(queries))
	e.errs = make([]error, len(queries))
	e.mu.Unlock()
	var wg sync.WaitGroup
	for i, text := range queries {
		wg.Add(1)
		go func(i int, text string) {
			defer wg.Done()
			res, err := d.Search(ctx, text, quiet, 100)
			if errors.Is(err, slskd.ErrBusy) || errors.Is(err, slskd.ErrUnreachable) {
				s.refund() // it never reached Soulseek
			}
			s.add(q, e, i, res, err)
		}(i, text)
	}
	wg.Wait()
	e.mu.Lock()
	defer e.mu.Unlock()
	// One search failing does not lose the other's answer.
	failed := 0
	for _, err := range e.errs {
		if err != nil {
			failed++
		}
	}
	if failed == len(queries) {
		e.err, e.finished = e.errs[0], true
		return
	}
	e.finished = true
	n := 0
	for _, r := range e.results {
		n += len(r)
	}
	log.Printf("slsksource: search %q (%d searches side by side): %d answers, %d releases in %s", q, len(queries), n, len(e.releases), time.Since(started).Round(100*time.Millisecond))
}

func (s *Searcher) fail(e *entry, err error) {
	e.mu.Lock()
	e.err, e.finished = err, true
	e.mu.Unlock()
}

// add records one finished search and rebuilds the releases from all that
// have finished so far.
func (s *Searcher) add(q string, e *entry, i int, res []slskd.Response, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.results[i], e.errs[i] = res, err
	if err != nil {
		return
	}
	e.releases = s.compose(q, e.results, e.errs)
	s.Store.Add(e.releases, s.now())
}

// compose is the answer to the searches finished so far.
func (s *Searcher) compose(q string, results [][]slskd.Response, errs []error) []library.Release {
	var responses []slskd.Response
	for i := range results {
		if errs[i] == nil {
			responses = append(responses, results[i]...)
		}
	}
	limit := 30
	if s.MaxResults != nil && s.MaxResults() > 0 {
		limit = s.MaxResults()
	}
	opts := library.Options{Query: q, LosslessOnly: s.LosslessOnly != nil && s.LosslessOnly(), Now: s.now()}
	// Folders that answered the query as asked come first and take two thirds of the answer;
	// the wider searches fill the rest, so they add to the exact matches and never crowd them out.
	all := library.Build(responses, opts)
	exact := map[string]bool{}
	if errs[0] == nil {
		for _, r := range library.Build(results[0], opts) {
			exact[r.User+"\x00"+r.Dir] = true
		}
	}
	var first, rest []library.Release
	for _, r := range all {
		if exact[r.User+"\x00"+r.Dir] {
			first = append(first, r)
		} else {
			rest = append(rest, r)
		}
	}
	keep := limit * 2 / 3
	if len(rest) == 0 {
		keep = limit
	}
	if len(first) < keep {
		keep = len(first)
	}
	releases := append([]library.Release{}, first[:min(keep, len(first))]...)
	for _, r := range rest {
		if len(releases) >= limit {
			break
		}
		releases = append(releases, r)
	}
	for _, r := range first[min(keep, len(first)):] {
		if len(releases) >= limit {
			break
		}
		releases = append(releases, r)
	}
	return releases
}

type notConfigured struct{}

func (notConfigured) Error() string { return "SlskSource has no settings yet" }

var errNotConfigured error = notConfigured{}
